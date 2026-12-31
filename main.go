package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed assets
var embeddedAssets embed.FS

var hexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type appLifecycle struct {
	mu             sync.Mutex
	activeClients  int32
	everConnected  atomic.Bool
	shutdownTimer  *time.Timer
	shutdownFunc   func()
	autoExitEnable bool
}

func (l *appLifecycle) clientConnected() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.activeClients++
	l.everConnected.Store(true)
	if l.shutdownTimer != nil {
		l.shutdownTimer.Stop()
		l.shutdownTimer = nil
	}
}

func (l *appLifecycle) clientDisconnected() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.activeClients > 0 {
		l.activeClients--
	}
	if l.autoExitEnable && l.everConnected.Load() && l.activeClients == 0 {
		if l.shutdownTimer != nil {
			l.shutdownTimer.Stop()
		}
		l.shutdownTimer = time.AfterFunc(6*time.Second, func() {
			l.mu.Lock()
			stillZero := l.activeClients == 0
			l.mu.Unlock()
			if stillZero && l.shutdownFunc != nil {
				l.shutdownFunc()
			}
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func checkExistingInstance(addr string) bool {
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Get("http://" + addr + "/api/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return false
	}
	return m["app"] == "ChurchSlideStudio"
}

func main() {
	noOpen := flag.Bool("no-open", false, "Do not automatically open browser window")
	portFlag := flag.Int("port", 18520, "Preferred local HTTP port")
	noAutoExit := flag.Bool("no-auto-exit", false, "Keep server running after browser closes")
	flag.Parse()

	initLocalStore()
	// Preload offline Bible (CUV + KJV) and 1,250 church hymns in background
	go func() {
		if err := offlineBible.load(); err != nil {
			store.logMsg("ERROR", "Failed to load offline Bible: "+err.Error())
		}
		if err := churchHymns.load(); err != nil {
			store.logMsg("ERROR", "Failed to load church hymns: "+err.Error())
		}
	}()

	preferredAddr := fmt.Sprintf("127.0.0.1:%d", *portFlag)
	ln, err := net.Listen("tcp", preferredAddr)
	if err != nil {
		// If our app is already running on this port, just focus/open it and exit
		if checkExistingInstance(preferredAddr) {
			if !*noOpen {
				openAppWindow("http://" + preferredAddr)
			}
			return
		}
		// Otherwise pick any free local port
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			store.logMsg("ERROR", "Unable to bind local port: "+err.Error())
			os.Exit(1)
		}
	}

	actualAddr := ln.Addr().String()
	appURL := "http://" + actualAddr
	store.logMsg("INFO", "ChurchSlideStudio started at "+appURL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lifecycle := &appLifecycle{
		autoExitEnable: !*noAutoExit,
		shutdownFunc:   cancel,
	}

	mux := http.NewServeMux()

	// Static embedded JS & built-in church background assets
	jsFS, err := fs.Sub(embeddedAssets, "assets/js")
	if err != nil {
		os.Exit(1)
	}
	mux.Handle("/js/", http.StripPrefix("/js/", http.FileServer(http.FS(jsFS))))

	bgFS, err := fs.Sub(embeddedAssets, "assets/bg")
	if err != nil {
		os.Exit(1)
	}
	mux.Handle("/bg/", http.StripPrefix("/bg/", http.FileServer(http.FS(bgFS))))

	// Main page & PHP-compatible ?action=save
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost && r.URL.Query().Get("action") == "save" {
			handleSaveSlide(w, r)
			return
		}
		b, err := embeddedAssets.ReadFile("assets/index.html")
		if err != nil {
			http.Error(w, "UI asset missing", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(b)
	})

	// Health check
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"ok":      true,
			"app":     "ChurchSlideStudio",
			"dataDir": store.dataDir,
		})
	})

	// SSE heartbeat for clean auto-exit when window closes
	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unsupported", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		lifecycle.clientConnected()
		defer lifecycle.clientDisconnected()

		_, _ = fmt.Fprintf(w, "event: connected\ndata: ok\n\n")
		flusher.Flush()

		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = fmt.Fprintf(w, ": ping\n\n")
				flusher.Flush()
			}
		}
	})

	// Explicit shutdown button
	mux.HandleFunc("/api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false, "error": "Method not allowed"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() {
			time.Sleep(250 * time.Millisecond)
			cancel()
		}()
	})

	// Bible metadata (66 books + versions)
	mux.HandleFunc("/api/bible/meta", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"ok":       true,
			"books":    bibleBooks,
			"versions": bibleVersions,
		})
	})

	// Chapter verse count helper
	mux.HandleFunc("/api/bible/verses-count", func(w http.ResponseWriter, r *http.Request) {
		bookCode := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("book")))
		chap, _ := strconv.Atoi(r.URL.Query().Get("chap"))
		if chap < 1 {
			chap = 1
		}
		cnt := getChapterVerseCount(bookCode, chap)
		writeJSON(w, 200, map[string]any{"ok": true, "count": cnt})
	})

	// Bible query (supports ?ref=詩篇 23:1-6 OR ?book=psa&chap=23&sec=1-6&version=cuv_church)
	mux.HandleFunc("/api/bible/query", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		version := strings.TrimSpace(q.Get("version"))
		if version == "" || version == "cuv_offline" {
			version = "cuv_church"
		}

		var book *BookMeta
		var chap int
		var sec string

		if refStr := strings.TrimSpace(q.Get("ref")); refStr != "" {
			parsed, err := parseBibleRef(refStr)
			if err != nil {
				writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			book = parsed.Book
			chap = parsed.Chapter
			sec = parsed.VerseSpec
		} else {
			book = findBookByCode(q.Get("book"))
			if book == nil {
				book = findBook(q.Get("book"))
			}
			if book == nil {
				writeJSON(w, 400, map[string]any{"ok": false, "error": "請選擇聖經書卷"})
				return
			}
			var err error
			chap, err = strconv.Atoi(strings.TrimSpace(q.Get("chap")))
			if err != nil || chap < 1 || chap > book.Chapters {
				writeJSON(w, 400, map[string]any{"ok": false, "error": fmt.Sprintf("%s 共有 %d 章", book.Name, book.Chapters)})
				return
			}
			sec = strings.TrimSpace(q.Get("sec"))
		}

		var verses []BibleVerse
		versionName := "教會版和合本（內建離線）"
		fallback := false
		var err error

		switch version {
		case "cuv_church":
			verses, err = queryOfflineBible(book, chap, sec, "cuv_church")
		case "cuv_kjv":
			versionName = "教會和合本 + KJV（內建離線雙語）"
			verses, err = queryOfflineBible(book, chap, sec, "cuv_kjv")
		case "kjv_offline":
			versionName = "英文 KJV（內建離線）"
			verses, err = queryOfflineBible(book, chap, sec, "kjv_offline")
		default:
			verses, versionName, err = queryFHLBible(book, chap, sec, version)
			if err != nil {
				if offVerses, offErr := queryOfflineBible(book, chap, sec, "cuv_church"); offErr == nil {
					verses = offVerses
					versionName = "教會版和合本（離線備援）"
					fallback = true
					err = nil
				}
			}
		}

		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}

		refLabel := fmt.Sprintf("%s %d", book.Name, chap)
		if sec != "" {
			refLabel = fmt.Sprintf("%s %d:%s", book.Name, chap, sec)
		} else if len(verses) > 0 {
			refLabel = fmt.Sprintf("%s %d:%d-%d", book.Name, chap, verses[0].Verse, verses[len(verses)-1].Verse)
		}

		writeJSON(w, 200, map[string]any{
			"ok":          true,
			"reference":   refLabel,
			"bookName":    book.Name,
			"bookCode":    book.Code,
			"chapter":     chap,
			"version":     version,
			"versionName": versionName,
			"fallback":    fallback,
			"verses":      verses,
		})
	})

	// Church Hymns (1,250 built-in hymns + S1/S2 crossref)
	mux.HandleFunc("/api/hymns/volumes", func(w http.ResponseWriter, r *http.Request) {
		vols, total, err := churchHymns.listVolumes()
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "total": total, "volumes": vols})
	})

	mux.HandleFunc("/api/hymns/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		vol := r.URL.Query().Get("vol")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, total, err := churchHymns.search(q, vol, limit)
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "total": total, "items": items})
	})

	mux.HandleFunc("/api/hymns/get", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			id = strings.TrimSpace(r.URL.Query().Get("code"))
		}
		h, err := churchHymns.getByIDOrCode(id)
		if err != nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "hymn": h})
	})

	// Bible keyword search (offline instant search)
	mux.HandleFunc("/api/bible/search", func(w http.ResponseWriter, r *http.Request) {
		kw := strings.TrimSpace(r.URL.Query().Get("q"))
		if kw == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "請輸入搜尋關鍵字"})
			return
		}
		results, err := searchOfflineBible(kw, 40)
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":      true,
			"keyword": kw,
			"count":   len(results),
			"results": results,
		})
	})

	// Church / Hymn URL scraper
	mux.HandleFunc("/api/fetch-url", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false, "error": "Method not allowed"})
			return
		}
		var req struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "無效的請求格式"})
			return
		}
		page, err := scrapeChurchPage(req.URL)
		if err != nil {
			store.logMsg("WARN", "Fetch URL failed ("+req.URL+"): "+err.Error())
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		store.logMsg("INFO", fmt.Sprintf("Fetched URL %s (%d lines)", page.SourceURL, page.Lines))
		writeJSON(w, 200, map[string]any{
			"ok":   true,
			"page": page,
		})
	})

	// Local storage endpoints
	mux.HandleFunc("/api/save", handleSaveSlide)
	mux.HandleFunc("/api/saved", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			items, err := store.listSaved()
			if err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "items": items})
		case http.MethodDelete:
			id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
			if err != nil || id <= 0 {
				writeJSON(w, 400, map[string]any{"ok": false, "error": "無效的 ID"})
				return
			}
			if err := store.deleteSaved(id); err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeJSON(w, 405, map[string]any{"ok": false, "error": "Method not allowed"})
		}
	})

	mux.HandleFunc("/api/deck", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			b, err := store.loadDeck()
			if err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			if len(b) == 0 {
				writeJSON(w, 200, map[string]any{"ok": true, "deck": nil})
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(`{"ok":true,"deck":`))
			_, _ = w.Write(b)
			_, _ = w.Write([]byte(`}`))
		case http.MethodPost:
			body, err := io.ReadAll(io.LimitReader(r.Body, 25*1024*1024))
			if err != nil || !json.Valid(body) {
				writeJSON(w, 400, map[string]any{"ok": false, "error": "無效的簡報資料"})
				return
			}
			if err := store.saveDeck(body); err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeJSON(w, 405, map[string]any{"ok": false, "error": "Method not allowed"})
		}
	})

	srv := &http.Server{
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
	}

	// Listen for OS signals
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sigCh:
			cancel()
		case <-ctx.Done():
		}
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			store.logMsg("ERROR", "HTTP server error: "+err.Error())
			cancel()
		}
	}()

	if !*noOpen {
		time.Sleep(150 * time.Millisecond)
		openAppWindow(appURL)
	}

	<-ctx.Done()
	store.logMsg("INFO", "ChurchSlideStudio stopped")
}

func handleSaveSlide(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "Method not allowed"})
		return
	}
	var req struct {
		Text     string `json:"text"`
		FontSize int    `json:"fontSize"`
		Bg       string `json:"bg"`
		Tc       string `json:"tc"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "資料格式錯誤"})
		return
	}
	txt := strings.TrimSpace(req.Text)
	if txt == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "投影片文字不能為空"})
		return
	}
	fsVal := req.FontSize
	if fsVal < 12 {
		fsVal = 12
	}
	if fsVal > 120 {
		fsVal = 120
	}
	bg := req.Bg
	if !hexColorRe.MatchString(bg) {
		bg = "#faf6ee"
	}
	tc := req.Tc
	if !hexColorRe.MatchString(tc) {
		tc = "#5c4028"
	}
	runes := []rune(txt)
	title := txt
	if len(runes) > 36 {
		title = string(runes[:36]) + "…"
	}
	title = strings.ReplaceAll(title, "\n", " ")

	saved, err := store.saveSlide(SavedSlide{
		Title:     title,
		Content:   txt,
		FontSize:  fsVal,
		BgColor:   bg,
		TextColor: tc,
	})
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	store.logMsg("INFO", fmt.Sprintf("Slide saved #%d", saved.ID))
	writeJSON(w, 200, map[string]any{"ok": true, "id": saved.ID, "item": saved})
}
