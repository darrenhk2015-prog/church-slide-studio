package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

func TestOfflineChurchBibleQueries(t *testing.T) {
	cases := []struct {
		ref      string
		mode     string
		wantCnt  int
		contains string
		enHint   string
	}{
		{"詩篇 23:1-6", "cuv_church", 6, "耶和華是我的牧者", ""},
		{"詩 23：1－3", "cuv_kjv", 3, "青草地", "green pastures"},
		{"約 3:16", "cuv_kjv", 1, "神愛世人", "God so loved the world"},
		{"可 1:1", "cuv_church", 1, "耶穌基督福音", ""},
		{"太5:1-12", "cuv_church", 12, "虛心的人有福了", ""},
		{"創 1:1", "cuv_church", 1, "神創造天地", ""},
		{"啟 22:21", "cuv_church", 1, "主耶穌的恩惠", ""},
		{"Psalm 117", "kjv_offline", 2, "O praise the LORD", ""},
	}

	for _, tc := range cases {
		parsed, err := parseBibleRef(tc.ref)
		if err != nil {
			t.Fatalf("parseBibleRef(%q) failed: %v", tc.ref, err)
		}
		verses, err := queryOfflineBible(parsed.Book, parsed.Chapter, parsed.VerseSpec, tc.mode)
		if err != nil {
			t.Fatalf("queryOfflineBible(%q, %q) failed: %v", tc.ref, tc.mode, err)
		}
		if len(verses) != tc.wantCnt {
			t.Fatalf("ref %q: got %d verses, want %d", tc.ref, len(verses), tc.wantCnt)
		}
		var joined, joinedEn strings.Builder
		for _, v := range verses {
			joined.WriteString(v.Text)
			joinedEn.WriteString(v.TextEn)
		}
		if !strings.Contains(joined.String(), tc.contains) {
			t.Fatalf("ref %q: text %q does not contain %q", tc.ref, joined.String(), tc.contains)
		}
		if tc.enHint != "" && !strings.Contains(joinedEn.String(), tc.enHint) {
			t.Fatalf("ref %q: english text %q does not contain %q", tc.ref, joinedEn.String(), tc.enHint)
		}
	}
}

func TestOfflineBibleSearch(t *testing.T) {
	res, err := searchOfflineBible("耶和華是我的牧者", 10)
	if err != nil {
		t.Fatalf("zh search failed: %v", err)
	}
	if len(res) == 0 || res[0].BookCode != "psa" || res[0].Chapter != 23 || res[0].Verse != 1 {
		t.Fatalf("unexpected zh search result: %+v", res)
	}
	resEn, err := searchOfflineBible("God so loved the world", 10)
	if err != nil || len(resEn) == 0 || resEn[0].BookCode != "jhn" {
		t.Fatalf("unexpected en search result: %+v, err=%v", resEn, err)
	}
}

func TestChurchHymns1250(t *testing.T) {
	vols, total, err := churchHymns.listVolumes()
	if err != nil {
		t.Fatalf("load hymns failed: %v", err)
	}
	if total != 1250 {
		t.Fatalf("expected 1250 hymns, got %d", total)
	}
	if len(vols) < 15 {
		t.Fatalf("expected >=15 volumes, got %d", len(vols))
	}

	// Verify S1-271 contains 「捨己」
	h271, err := churchHymns.getByIDOrCode("S1-271")
	if err != nil {
		t.Fatalf("get S1-271 failed: %v", err)
	}
	if !strings.Contains(h271.CleanLyrics, "捨己") {
		t.Fatalf("expected S1-271 to contain 捨己, got: %s", h271.CleanLyrics)
	}

	// Verify oldRef crossref lookup (L-01 -> S1-001)
	hits, _, err := churchHymns.search("L-01", "all", 10)
	if err != nil || len(hits) == 0 || hits[0].Code != "S1-001" {
		t.Fatalf("oldRef search L-01 failed: hits=%+v err=%v", hits, err)
	}

	// Verify beat mark stripping during lyric search (H11-001 has 永^遠^)
	hits2, _, err := churchHymns.search("耶和華是我的名，直到永遠", "all", 10)
	if err != nil || len(hits2) == 0 || hits2[0].Code != "H11-001" {
		t.Fatalf("clean lyric search failed: hits=%+v err=%v", hits2, err)
	}
}

func TestBig5HTMLDecoding(t *testing.T) {
	utf8HTML := `<html><head><meta charset="big5"><title>奇異恩典 - 教會詩歌網</title></head><body><nav>首頁 關於我們</nav><div class="lyrics">奇異恩典，何等甘甜，<br>我罪已得赦免；</div><footer>版權所有</footer></body></html>`
	var buf bytes.Buffer
	w := transform.NewWriter(&buf, traditionalchinese.Big5.NewEncoder())
	_, _ = w.Write([]byte(utf8HTML))
	_ = w.Close()

	decoded := decodeHTMLBytes(buf.Bytes(), "text/html; charset=big5")
	if !strings.Contains(decoded, "奇異恩典，何等甘甜") {
		t.Fatalf("Big5 decode failed, got: %s", decoded)
	}
}

func TestLocalStoreCRUD(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "church-slide-test")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	s := &LocalStore{dataDir: tmpDir}
	saved, err := s.saveSlide(SavedSlide{
		Title:     "主日崇拜",
		Content:   "主日崇拜\n歡迎蒞臨",
		FontSize:  60,
		BgColor:   "#faf6ee",
		TextColor: "#5c4028",
	})
	if err != nil || saved.ID != 1 {
		t.Fatalf("saveSlide failed: %+v, err=%v", saved, err)
	}
	list, err := s.listSaved()
	if err != nil || len(list) != 1 {
		t.Fatalf("listSaved failed: len=%d, err=%v", len(list), err)
	}
	if err := s.deleteSaved(saved.ID); err != nil {
		t.Fatalf("deleteSaved failed: %v", err)
	}
}

func TestSaveHandlerValidation(t *testing.T) {
	tmpDir, _ := os.MkdirTemp("", "church-slide-http")
	defer os.RemoveAll(tmpDir)
	store = &LocalStore{dataDir: tmpDir}

	req := httptest.NewRequest(http.MethodPost, "/api/save", strings.NewReader(`{"text":"詩篇 23:1","fontSize":42,"bg":"#1e293b","tc":"#f5d08a"}`))
	rr := httptest.NewRecorder()
	handleSaveSlide(rr, req)
	if rr.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || resp["ok"] != true {
		t.Fatalf("unexpected response: %s", rr.Body.String())
	}
}

func TestEmbeddedAssetsPresent(t *testing.T) {
	paths := []string{
		"assets/index.html",
		"assets/js/pptxgen.bundle.js",
		"assets/js/html2canvas.min.js",
		"assets/js/jspdf.umd.min.js",
		"assets/data/bible-cuv.json.gz",
		"assets/data/kjv.json.gz",
		"assets/data/hymns.json.gz",
		"assets/data/hymn-compiled-crossref.json.gz",
		"assets/bg/sunrise.jpg",
		"assets/bg/pastures.jpg",
		"assets/bg/starry.jpg",
		"assets/bg/sanctuary.jpg",
		"assets/bg/ocean.jpg",
		"assets/bg/linen.jpg",
	}
	for _, p := range paths {
		b, err := embeddedAssets.ReadFile(p)
		if err != nil || len(b) < 1000 {
			t.Fatalf("embedded asset %s missing or too small: len=%d err=%v", p, len(b), err)
		}
	}
}
