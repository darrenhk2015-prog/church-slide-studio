package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

type ScrapedPage struct {
	Title     string `json:"title"`
	Text      string `json:"text"`
	SourceURL string `json:"sourceUrl"`
	Lines     int    `json:"lines"`
}

func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsPrivate() || ip.IsUnspecified() {
		return true
	}
	return false
}

func validateExternalURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("網址格式錯誤")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("僅支援 http:// 或 https:// 網址")
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("缺少網站主機名稱")
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".local") {
		return nil, fmt.Errorf("不支援本機網址")
	}
	if ip := net.ParseIP(host); ip != nil && isPrivateIP(ip) {
		return nil, fmt.Errorf("不支援內部網路位址")
	}
	return u, nil
}

var metaCharsetRe = regexp.MustCompile(`(?i)charset\s*=\s*["']?([a-z0-9\-_]+)`)

func decodeHTMLBytes(raw []byte, contentType string) string {
	charset := ""
	if m := metaCharsetRe.FindStringSubmatch(contentType); len(m) > 1 {
		charset = strings.ToLower(strings.TrimSpace(m[1]))
	}
	if charset == "" {
		headLen := len(raw)
		if headLen > 4096 {
			headLen = 4096
		}
		if m := metaCharsetRe.FindStringSubmatch(string(raw[:headLen])); len(m) > 1 {
			charset = strings.ToLower(strings.TrimSpace(m[1]))
		}
	}

	var enc encoding.Encoding
	switch {
	case strings.Contains(charset, "big5") || strings.Contains(charset, "cp950"):
		enc = traditionalchinese.Big5
	case strings.Contains(charset, "gb18030"):
		enc = simplifiedchinese.GB18030
	case strings.Contains(charset, "gbk") || strings.Contains(charset, "gb2312") || strings.Contains(charset, "cp936"):
		enc = simplifiedchinese.GBK
	}

	if enc != nil {
		if decoded, err := io.ReadAll(transform.NewReader(bytes.NewReader(raw), enc.NewDecoder())); err == nil {
			return string(decoded)
		}
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	// Fallback try Big5 then GB18030 for legacy HK/TW/CN church sites
	if decoded, err := io.ReadAll(transform.NewReader(bytes.NewReader(raw), traditionalchinese.Big5.NewDecoder())); err == nil {
		return string(decoded)
	}
	if decoded, err := io.ReadAll(transform.NewReader(bytes.NewReader(raw), simplifiedchinese.GB18030.NewDecoder())); err == nil {
		return string(decoded)
	}
	return string(raw)
}

func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func shouldSkipNode(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch strings.ToLower(n.Data) {
	case "script", "style", "noscript", "nav", "header", "footer", "aside", "form", "iframe", "svg", "button", "select", "input", "textarea", "canvas":
		return true
	}
	cls := strings.ToLower(attrVal(n, "class") + " " + attrVal(n, "id"))
	noiseTokens := []string{
		"navbar", "nav-menu", "navigation", "sidebar", "footer", "header", "breadcrumb",
		"comment", "disqus", "share", "social", "related", "recommend", "advert", "banner",
		"popup", "modal", "cookie", "copyright", "pagination", "pager", "menu", "search",
	}
	for _, tok := range noiseTokens {
		if strings.Contains(cls, tok) {
			// Do not accidentally skip main lyric/content wrapper if it contains positive hint
			if strings.Contains(cls, "lyric") || strings.Contains(cls, "hymn") || strings.Contains(cls, "song") || strings.Contains(cls, "content") || strings.Contains(cls, "article") {
				return false
			}
			return true
		}
	}
	return false
}

func extractNodeText(n *html.Node, b *strings.Builder) {
	if shouldSkipNode(n) {
		return
	}
	if n.Type == html.TextNode {
		s := strings.ReplaceAll(n.Data, "\u00a0", " ")
		s = strings.ReplaceAll(s, "\u200b", "")
		s = strings.ReplaceAll(s, "\r", "")
		// Collapse internal runs of whitespace to single spaces while preserving readability
		lines := strings.Split(s, "\n")
		for i, ln := range lines {
			ln = strings.TrimSpace(ln)
			if i > 0 {
				b.WriteString("\n")
			}
			if ln != "" {
				b.WriteString(ln)
			}
		}
		return
	}
	if n.Type == html.ElementNode {
		tag := strings.ToLower(n.Data)
		if tag == "br" {
			b.WriteString("\n")
			return
		}
		isBlock := false
		isPara := false
		switch tag {
		case "p", "section", "article", "blockquote", "h1", "h2", "h3", "h4":
			isPara = true
			isBlock = true
		case "div", "li", "tr", "pre", "dd", "dt":
			isBlock = true
		}
		if isPara {
			b.WriteString("\n\n")
		} else if isBlock {
			b.WriteString("\n")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			extractNodeText(c, b)
		}
		if isPara {
			b.WriteString("\n\n")
		} else if isBlock {
			b.WriteString("\n")
		}
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		extractNodeText(c, b)
	}
}

func countLinkTextLen(n *html.Node) int {
	if shouldSkipNode(n) {
		return 0
	}
	if n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") {
		var sb strings.Builder
		extractNodeText(n, &sb)
		return len([]rune(strings.TrimSpace(sb.String())))
	}
	total := 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		total += countLinkTextLen(c)
	}
	return total
}

func cleanExtractedText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	var out []string
	blankRun := 0
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		// Collapse multiple spaces inside line
		ln = regexp.MustCompile(`[ \t]{2,}`).ReplaceAllString(ln, " ")
		if ln == "" {
			blankRun++
			if blankRun == 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, ln)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

func scoreCandidate(n *html.Node) (float64, string) {
	var sb strings.Builder
	extractNodeText(n, &sb)
	cleaned := cleanExtractedText(sb.String())
	runes := []rune(cleaned)
	totalLen := len(runes)
	if totalLen < 12 {
		return 0, ""
	}
	linkLen := countLinkTextLen(n)
	linkRatio := float64(linkLen) / float64(totalLen)
	if linkRatio > 0.55 {
		return 0, ""
	}

	cjkCount := 0
	for _, r := range runes {
		if unicode.Is(unicode.Han, r) {
			cjkCount++
		}
	}
	lines := strings.Split(cleaned, "\n")
	nonEmptyLines := 0
	for _, ln := range lines {
		if strings.TrimSpace(ln) != "" {
			nonEmptyLines++
		}
	}

	score := float64(totalLen)*(1.0-linkRatio) + float64(nonEmptyLines)*14.0 + float64(cjkCount)*0.6

	cls := strings.ToLower(attrVal(n, "class") + " " + attrVal(n, "id"))
	tag := strings.ToLower(n.Data)
	boostHints := []string{"lyric", "hymn", "song", "poem", "verse", "worship", "bible", "scripture", "entry-content", "post-content", "article-content", "main-content"}
	for _, h := range boostHints {
		if strings.Contains(cls, h) {
			score *= 2.4
			break
		}
	}
	if tag == "article" || tag == "main" || tag == "pre" {
		score *= 1.5
	}
	// Slight penalty for overly huge whole-page containers when a tighter content box exists
	if totalLen > 8000 {
		score *= 0.45
	}
	return score, cleaned
}

func cleanTitle(t string) string {
	t = strings.TrimSpace(t)
	t = regexp.MustCompile(`\s+`).ReplaceAllString(t, " ")
	// Strip common site suffixes like "歌名 - 某某詩歌網" or "歌名 | 教會網站"
	for _, sep := range []string{" | ", " - ", " – ", " — ", "｜", " :: "} {
		if idx := strings.Index(t, sep); idx > 2 {
			t = strings.TrimSpace(t[:idx])
		}
	}
	return t
}

func scrapeChurchPage(rawURL string) (*ScrapedPage, error) {
	u, err := validateExternalURL(rawURL)
	if err != nil {
		return nil, err
	}

	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("重新導向次數過多")
			}
			_, err := validateExternalURL(req.URL.String())
			return err
		},
	}

	req, err := http.NewRequest("GET", u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-TW,zh-HK;q=0.9,zh;q=0.8,en;q=0.7")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("無法連線至網站：%v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("網站回傳錯誤狀態碼 HTTP %d", resp.StatusCode)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("讀取網頁內容失敗：%v", err)
	}

	htmlStr := decodeHTMLBytes(rawBytes, resp.Header.Get("Content-Type"))
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return nil, fmt.Errorf("解析網頁 HTML 失敗：%v", err)
	}

	var pageTitle, ogTitle, h1Title string
	var bestScore float64
	var bestText string
	var bodyNode *html.Node

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			switch tag {
			case "title":
				if pageTitle == "" && n.FirstChild != nil {
					pageTitle = strings.TrimSpace(n.FirstChild.Data)
				}
			case "meta":
				if strings.EqualFold(attrVal(n, "property"), "og:title") && ogTitle == "" {
					ogTitle = strings.TrimSpace(attrVal(n, "content"))
				}
			case "h1":
				if h1Title == "" {
					var sb strings.Builder
					extractNodeText(n, &sb)
					h1Title = strings.TrimSpace(sb.String())
				}
			case "body":
				bodyNode = n
			}

			if !shouldSkipNode(n) && (tag == "article" || tag == "main" || tag == "section" || tag == "div" || tag == "pre" || tag == "td") {
				sc, txt := scoreCandidate(n)
				if sc > bestScore {
					bestScore = sc
					bestText = txt
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	if bestText == "" && bodyNode != nil {
		var sb strings.Builder
		extractNodeText(bodyNode, &sb)
		bestText = cleanExtractedText(sb.String())
	}

	if strings.TrimSpace(bestText) == "" {
		return nil, fmt.Errorf("無法從該網頁擷取文字內容（可能是圖片或動態載入頁面，建議直接複製歌詞貼上）")
	}

	title := h1Title
	if title == "" {
		title = ogTitle
	}
	if title == "" {
		title = pageTitle
	}
	title = cleanTitle(title)

	lineCount := 0
	for _, ln := range strings.Split(bestText, "\n") {
		if strings.TrimSpace(ln) != "" {
			lineCount++
		}
	}

	return &ScrapedPage{
		Title:     title,
		Text:      bestText,
		SourceURL: resp.Request.URL.String(),
		Lines:     lineCount,
	}, nil
}
