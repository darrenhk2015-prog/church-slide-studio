package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type BookMeta struct {
	Index     int      `json:"index"`
	Code      string   `json:"code"`      // lowercase slug from bible-cuv.json, e.g. "psa", "mrk"
	Name      string   `json:"name"`      // e.g. "詩篇"
	Short     string   `json:"short"`     // e.g. "詩"
	Testament string   `json:"testament"` // "OT" or "NT"
	Chapters  int      `json:"chapters"`
	Aliases   []string `json:"-"`
}

type BibleVerse struct {
	BookCode  string `json:"bookCode"`
	BookName  string `json:"bookName"`
	BookShort string `json:"bookShort"`
	Chapter   int    `json:"chapter"`
	Verse     int    `json:"verse"`
	Text      string `json:"text"`
	TextEn    string `json:"textEn,omitempty"`
}

type BibleVersion struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Offline bool   `json:"offline"`
}

var bibleVersions = []BibleVersion{
	{ID: "cuv_church", Name: "教會版和合本（內建離線・最速）", Offline: true},
	{ID: "cuv_kjv", Name: "中英雙語：教會和合本 + KJV（內建離線）", Offline: true},
	{ID: "kjv_offline", Name: "英文 KJV（內建離線）", Offline: true},
	{ID: "rcuv", Name: "和合本 2010 修訂版（線上 FHL）", Offline: false},
	{ID: "ncv", Name: "新譯本（線上 FHL）", Offline: false},
	{ID: "tcv2019", Name: "現代中文譯本 2019（線上 FHL）", Offline: false},
	{ID: "lcc", Name: "呂振中譯本（線上 FHL）", Offline: false},
	{ID: "csb", Name: "中文標準譯本（線上 FHL）", Offline: false},
}

var bibleBooks = []BookMeta{
	{1, "gen", "創世記", "創", "OT", 50, []string{"創世記", "创世记", "創", "创", "gen", "genesis"}},
	{2, "exo", "出埃及記", "出", "OT", 40, []string{"出埃及記", "出埃及记", "出", "exo", "exodus"}},
	{3, "lev", "利未記", "利", "OT", 27, []string{"利未記", "利未记", "利", "lev", "leviticus"}},
	{4, "num", "民數記", "民", "OT", 36, []string{"民數記", "民数记", "民", "num", "numbers"}},
	{5, "deu", "申命記", "申", "OT", 34, []string{"申命記", "申命记", "申", "deu", "deut", "deuteronomy"}},
	{6, "jos", "約書亞記", "書", "OT", 24, []string{"約書亞記", "约书亚记", "書", "书", "jos", "josh", "joshua"}},
	{7, "jdg", "士師記", "士", "OT", 21, []string{"士師記", "士师记", "士", "jdg", "judg", "judges"}},
	{8, "rut", "路得記", "得", "OT", 4, []string{"路得記", "路得记", "得", "rut", "ruth"}},
	{9, "1sa", "撒母耳記上", "撒上", "OT", 31, []string{"撒母耳記上", "撒母耳记上", "撒上", "1sa", "1sam", "1samuel"}},
	{10, "2sa", "撒母耳記下", "撒下", "OT", 24, []string{"撒母耳記下", "撒母耳记下", "撒下", "2sa", "2sam", "2samuel"}},
	{11, "1ki", "列王紀上", "王上", "OT", 22, []string{"列王紀上", "列王纪上", "列王記上", "王上", "1ki", "1kgs", "1kings"}},
	{12, "2ki", "列王紀下", "王下", "OT", 25, []string{"列王紀下", "列王纪下", "列王記下", "王下", "2ki", "2kgs", "2kings"}},
	{13, "1ch", "歷代志上", "代上", "OT", 29, []string{"歷代志上", "历代志上", "代上", "1ch", "1chr", "1chronicles"}},
	{14, "2ch", "歷代志下", "代下", "OT", 36, []string{"歷代志下", "历代志下", "代下", "2ch", "2chr", "2chronicles"}},
	{15, "ezr", "以斯拉記", "拉", "OT", 10, []string{"以斯拉記", "以斯拉记", "拉", "ezr", "ezra"}},
	{16, "neh", "尼希米記", "尼", "OT", 13, []string{"尼希米記", "尼希米记", "尼", "neh", "nehemiah"}},
	{17, "est", "以斯帖記", "斯", "OT", 10, []string{"以斯帖記", "以斯帖记", "斯", "est", "esther"}},
	{18, "job", "約伯記", "伯", "OT", 42, []string{"約伯記", "约伯记", "伯", "job"}},
	{19, "psa", "詩篇", "詩", "OT", 150, []string{"詩篇", "诗篇", "詩", "诗", "psa", "ps", "psalm", "psalms"}},
	{20, "pro", "箴言", "箴", "OT", 31, []string{"箴言", "箴", "pro", "prov", "proverbs"}},
	{21, "ecc", "傳道書", "傳", "OT", 12, []string{"傳道書", "传道书", "傳", "传", "ecc", "eccl", "ecclesiastes"}},
	{22, "sng", "雅歌", "歌", "OT", 8, []string{"雅歌", "歌", "sng", "song", "sos", "songofsolomon"}},
	{23, "isa", "以賽亞書", "賽", "OT", 66, []string{"以賽亞書", "以赛亚书", "賽", "赛", "isa", "isaiah"}},
	{24, "jer", "耶利米書", "耶", "OT", 52, []string{"耶利米書", "耶利米书", "耶", "jer", "jeremiah"}},
	{25, "lam", "耶利米哀歌", "哀", "OT", 5, []string{"耶利米哀歌", "哀歌", "哀", "lam", "lamentations"}},
	{26, "ezk", "以西結書", "結", "OT", 48, []string{"以西結書", "以西结书", "結", "结", "ezk", "eze", "ezek", "ezekiel"}},
	{27, "dan", "但以理書", "但", "OT", 12, []string{"但以理書", "但以理书", "但", "dan", "daniel"}},
	{28, "hos", "何西阿書", "何", "OT", 14, []string{"何西阿書", "何西阿书", "何", "hos", "hosea"}},
	{29, "jol", "約珥書", "珥", "OT", 3, []string{"約珥書", "约珥书", "珥", "jol", "joel"}},
	{30, "amo", "阿摩司書", "摩", "OT", 9, []string{"阿摩司書", "阿摩司书", "摩", "amo", "amos"}},
	{31, "oba", "俄巴底亞書", "俄", "OT", 1, []string{"俄巴底亞書", "俄巴底亚书", "俄", "oba", "obad", "obadiah"}},
	{32, "jon", "約拿書", "拿", "OT", 4, []string{"約拿書", "约拿书", "拿", "jon", "jonah"}},
	{33, "mic", "彌迦書", "彌", "OT", 7, []string{"彌迦書", "弥迦书", "彌", "弥", "mic", "micah"}},
	{34, "nam", "那鴻書", "鴻", "OT", 3, []string{"那鴻書", "那鸿书", "鴻", "鸿", "nam", "nah", "nahum"}},
	{35, "hab", "哈巴谷書", "哈", "OT", 3, []string{"哈巴谷書", "哈巴谷书", "哈", "hab", "habakkuk"}},
	{36, "zep", "西番雅書", "番", "OT", 3, []string{"西番雅書", "西番雅书", "番", "zep", "zeph", "zephaniah"}},
	{37, "hag", "哈該書", "該", "OT", 2, []string{"哈該書", "哈该书", "該", "该", "hag", "haggai"}},
	{38, "zec", "撒迦利亞書", "亞", "OT", 14, []string{"撒迦利亞書", "撒迦利亚书", "亞", "亚", "zec", "zech", "zechariah"}},
	{39, "mal", "瑪拉基書", "瑪", "OT", 4, []string{"瑪拉基書", "玛拉基书", "瑪", "玛", "mal", "malachi"}},
	{40, "mat", "馬太福音", "太", "NT", 28, []string{"馬太福音", "马太福音", "馬太", "太", "mat", "matt", "matthew"}},
	{41, "mrk", "馬可福音", "可", "NT", 16, []string{"馬可福音", "马可福音", "馬可", "可", "mrk", "mar", "mk", "mark"}},
	{42, "luk", "路加福音", "路", "NT", 24, []string{"路加福音", "路加", "路", "luk", "lk", "luke"}},
	{43, "jhn", "約翰福音", "約", "NT", 21, []string{"約翰福音", "约翰福音", "約翰", "約", "约", "jhn", "jn", "john"}},
	{44, "act", "使徒行傳", "徒", "NT", 28, []string{"使徒行傳", "使徒行传", "徒", "act", "acts"}},
	{45, "rom", "羅馬書", "羅", "NT", 16, []string{"羅馬書", "罗马书", "羅", "罗", "rom", "romans"}},
	{46, "1co", "哥林多前書", "林前", "NT", 16, []string{"哥林多前書", "哥林多前书", "林前", "1co", "1cor", "1corinthians"}},
	{47, "2co", "哥林多後書", "林後", "NT", 13, []string{"哥林多後書", "哥林多后书", "林後", "林后", "2co", "2cor", "2corinthians"}},
	{48, "gal", "加拉太書", "加", "NT", 6, []string{"加拉太書", "加拉太书", "加", "gal", "galatians"}},
	{49, "eph", "以弗所書", "弗", "NT", 6, []string{"以弗所書", "以弗所书", "弗", "eph", "ephesians"}},
	{50, "php", "腓立比書", "腓", "NT", 4, []string{"腓立比書", "腓立比书", "腓", "php", "phil", "philippians"}},
	{51, "col", "歌羅西書", "西", "NT", 4, []string{"歌羅西書", "歌罗西书", "西", "col", "colossians"}},
	{52, "1th", "帖撒羅尼迦前書", "帖前", "NT", 5, []string{"帖撒羅尼迦前書", "帖撒罗尼迦前书", "帖前", "1th", "1thess", "1thessalonians"}},
	{53, "2th", "帖撒羅尼迦後書", "帖後", "NT", 3, []string{"帖撒羅尼迦後書", "帖撒罗尼迦后书", "帖後", "帖后", "2th", "2thess", "2thessalonians"}},
	{54, "1ti", "提摩太前書", "提前", "NT", 6, []string{"提摩太前書", "提摩太前书", "提前", "1ti", "1tim", "1timothy"}},
	{55, "2ti", "提摩太後書", "提後", "NT", 4, []string{"提摩太後書", "提摩太后书", "提後", "提后", "2ti", "2tim", "2timothy"}},
	{56, "tit", "提多書", "多", "NT", 3, []string{"提多書", "提多书", "多", "tit", "titus"}},
	{57, "phm", "腓利門書", "門", "NT", 1, []string{"腓利門書", "腓利门书", "門", "门", "phm", "phlm", "philemon"}},
	{58, "heb", "希伯來書", "來", "NT", 13, []string{"希伯來書", "希伯来书", "來", "来", "heb", "hebrews"}},
	{59, "jas", "雅各書", "雅", "NT", 5, []string{"雅各書", "雅各书", "雅", "jas", "james"}},
	{60, "1pe", "彼得前書", "彼前", "NT", 5, []string{"彼得前書", "彼得前书", "彼前", "1pe", "1pet", "1peter"}},
	{61, "2pe", "彼得後書", "彼後", "NT", 3, []string{"彼得後書", "彼得后书", "彼後", "彼后", "2pe", "2pet", "2peter"}},
	{62, "1jn", "約翰一書", "約一", "NT", 5, []string{"約翰一書", "约翰一书", "約壹", "約一", "约一", "1jn", "1john"}},
	{63, "2jn", "約翰二書", "約二", "NT", 1, []string{"約翰二書", "约翰二书", "約貳", "約二", "约二", "2jn", "2john"}},
	{64, "3jn", "約翰三書", "約三", "NT", 1, []string{"約翰三書", "约翰三书", "約參", "約三", "约三", "3jn", "3john"}},
	{65, "jud", "猶大書", "猶", "NT", 1, []string{"猶大書", "犹大书", "猶", "犹", "jud", "jude"}},
	{66, "rev", "啟示錄", "啟", "NT", 22, []string{"啟示錄", "启示录", "啟", "启", "rev", "revelation"}},
}

type churchBibleFile struct {
	Version string `json:"version"`
	Source  string `json:"source"`
	Books   []struct {
		Slug     string     `json:"slug"`
		Name     string     `json:"name"`
		Title    string     `json:"title"`
		Chapters [][]string `json:"chapters"`
	} `json:"books"`
}

type BibleStore struct {
	once    sync.Once
	err     error
	cuv     map[string][][]string // slug -> chapters (0-indexed) -> verses (0-indexed)
	kjv     map[string][][]string // slug -> chapters (0-indexed) -> verses (0-indexed)
	cuvMeta string
}

var offlineBible BibleStore

func readGzipJSON(assetPath string, dest any) error {
	raw, err := embeddedAssets.ReadFile(assetPath)
	if err != nil {
		return err
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer gz.Close()
	return json.NewDecoder(gz).Decode(dest)
}

func (bs *BibleStore) load() error {
	bs.once.Do(func() {
		var cuvFile churchBibleFile
		if err := readGzipJSON("assets/data/bible-cuv.json.gz", &cuvFile); err != nil {
			bs.err = fmt.Errorf("載入教會和合本失敗: %w", err)
			return
		}
		bs.cuv = make(map[string][][]string, len(cuvFile.Books))
		for _, b := range cuvFile.Books {
			bs.cuv[strings.ToLower(b.Slug)] = b.Chapters
		}
		bs.cuvMeta = cuvFile.Source

		var kjvMap map[string][][]string
		if err := readGzipJSON("assets/data/kjv.json.gz", &kjvMap); err == nil {
			bs.kjv = make(map[string][][]string, len(kjvMap))
			for slug, chs := range kjvMap {
				bs.kjv[strings.ToLower(slug)] = chs
			}
		}
	})
	return bs.err
}

func findBook(token string) *BookMeta {
	t := strings.ToLower(strings.TrimSpace(token))
	t = strings.ReplaceAll(t, " ", "")
	for i := range bibleBooks {
		b := &bibleBooks[i]
		if b.Code == t || b.Name == token || b.Short == token {
			return b
		}
		for _, al := range b.Aliases {
			if strings.ToLower(al) == t {
				return b
			}
		}
	}
	return nil
}

func findBookByCode(code string) *BookMeta {
	c := strings.ToLower(strings.TrimSpace(code))
	if c == "mar" {
		c = "mrk"
	}
	for i := range bibleBooks {
		if bibleBooks[i].Code == c {
			return &bibleBooks[i]
		}
	}
	return nil
}

func parseVerseSpec(spec string, maxVerse int) ([]int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		res := make([]int, 0, maxVerse)
		for i := 1; i <= maxVerse; i++ {
			res = append(res, i)
		}
		return res, nil
	}
	replacer := strings.NewReplacer(
		"－", "-", "—", "-", "–", "-", "~", "-", "～", "-", "至", "-", "到", "-",
		"，", ",", "、", ",", "；", ",",
	)
	spec = replacer.Replace(spec)
	seen := make(map[int]bool)
	var out []int
	for _, p := range strings.Split(spec, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(p, "-") {
			bounds := strings.SplitN(p, "-", 2)
			start, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			end, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 != nil || err2 != nil || start < 1 || end < start {
				return nil, fmt.Errorf("無效的節數範圍：%s", p)
			}
			if maxVerse > 0 && end > maxVerse {
				end = maxVerse
			}
			for v := start; v <= end; v++ {
				if !seen[v] {
					seen[v] = true
					out = append(out, v)
				}
			}
		} else {
			v, err := strconv.Atoi(p)
			if err != nil || v < 1 {
				return nil, fmt.Errorf("無效的節數：%s", p)
			}
			if maxVerse > 0 && v > maxVerse {
				continue
			}
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("找不到指定的節數")
	}
	sort.Ints(out)
	return out, nil
}

var refRegex = regexp.MustCompile(`^([^\d\s:：]+(?:\s*[^\d\s:：]+)*|\d\s*[A-Za-z]+)\s*(\d+)\s*(?:[:：章\.]\s*([\d\-,，、\s－—–~～至到]+))?$`)

type ParsedRef struct {
	Book      *BookMeta
	Chapter   int
	VerseSpec string
}

func parseBibleRef(input string) (*ParsedRef, error) {
	s := strings.TrimSpace(input)
	s = strings.ReplaceAll(s, "第", "")
	s = strings.ReplaceAll(s, "節", "")
	s = strings.ReplaceAll(s, "节", "")
	s = strings.ReplaceAll(s, "章", ":")
	s = strings.TrimSuffix(s, ":")
	m := refRegex.FindStringSubmatch(s)
	if m == nil {
		return nil, fmt.Errorf("無法解析經文格式，請使用例如「詩篇 23:1-6」或「約 3:16」")
	}
	book := findBook(m[1])
	if book == nil {
		return nil, fmt.Errorf("找不到書卷「%s」", strings.TrimSpace(m[1]))
	}
	chap, err := strconv.Atoi(m[2])
	if err != nil || chap < 1 || chap > book.Chapters {
		return nil, fmt.Errorf("%s 共有 %d 章，無第 %s 章", book.Name, book.Chapters, m[2])
	}
	return &ParsedRef{Book: book, Chapter: chap, VerseSpec: strings.TrimSpace(m[3])}, nil
}

func queryOfflineBible(book *BookMeta, chap int, verseSpec string, mode string) ([]BibleVerse, error) {
	if err := offlineBible.load(); err != nil {
		return nil, err
	}
	cuvChs, ok := offlineBible.cuv[book.Code]
	if !ok || chap < 1 || chap > len(cuvChs) {
		return nil, fmt.Errorf("%s 沒有第 %d 章", book.Name, chap)
	}
	cuvVerses := cuvChs[chap-1]
	var kjvVerses []string
	if kChs, ok := offlineBible.kjv[book.Code]; ok && chap <= len(kChs) {
		kjvVerses = kChs[chap-1]
	}

	maxV := len(cuvVerses)
	if mode == "kjv_offline" && len(kjvVerses) > maxV {
		maxV = len(kjvVerses)
	}
	verseNums, err := parseVerseSpec(verseSpec, maxV)
	if err != nil {
		return nil, err
	}

	out := make([]BibleVerse, 0, len(verseNums))
	for _, v := range verseNums {
		var zh, en string
		if v-1 < len(cuvVerses) {
			zh = strings.TrimSpace(cuvVerses[v-1])
		}
		if v-1 < len(kjvVerses) {
			en = strings.TrimSpace(kjvVerses[v-1])
		}
		switch mode {
		case "kjv_offline":
			if en != "" {
				out = append(out, BibleVerse{
					BookCode: book.Code, BookName: book.Name, BookShort: book.Short,
					Chapter: chap, Verse: v, Text: en,
				})
			}
		case "cuv_kjv":
			if zh != "" || en != "" {
				out = append(out, BibleVerse{
					BookCode: book.Code, BookName: book.Name, BookShort: book.Short,
					Chapter: chap, Verse: v, Text: zh, TextEn: en,
				})
			}
		default: // cuv_church
			if zh != "" {
				out = append(out, BibleVerse{
					BookCode: book.Code, BookName: book.Name, BookShort: book.Short,
					Chapter: chap, Verse: v, Text: zh,
				})
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("找不到指定節數（%s 第 %d 章共 %d 節）", book.Name, chap, maxV)
	}
	return out, nil
}

type fhlResponse struct {
	Status string `json:"status"`
	VName  string `json:"v_name"`
	Record []struct {
		Chap      int    `json:"chap"`
		Sec       int    `json:"sec"`
		BibleText string `json:"bible_text"`
	} `json:"record"`
}

func queryFHLBible(book *BookMeta, chap int, verseSpec string, version string) ([]BibleVerse, string, error) {
	q := url.Values{}
	q.Set("chineses", book.Short)
	q.Set("chap", strconv.Itoa(chap))
	if strings.TrimSpace(verseSpec) != "" {
		replacer := strings.NewReplacer(
			"－", "-", "—", "-", "–", "-", "~", "-", "～", "-", "至", "-", "到", "-",
			"，", ",", "、", ",", " ", "",
		)
		q.Set("sec", replacer.Replace(strings.TrimSpace(verseSpec)))
	}
	q.Set("version", version)
	q.Set("strong", "0")
	q.Set("gb", "0")

	endpoint := "https://bible.fhl.net/json/qb.php?" + q.Encode()
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "ChurchSlideStudio/2.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, "", fmt.Errorf("FHL API HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, "", err
	}
	var parsed fhlResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, "", err
	}
	if parsed.Status != "success" || len(parsed.Record) == 0 {
		return nil, "", fmt.Errorf("查無此節經文")
	}
	out := make([]BibleVerse, 0, len(parsed.Record))
	for _, r := range parsed.Record {
		txt := strings.TrimSpace(r.BibleText)
		if txt == "" || txt == "a" {
			continue
		}
		out = append(out, BibleVerse{
			BookCode:  book.Code,
			BookName:  book.Name,
			BookShort: book.Short,
			Chapter:   r.Chap,
			Verse:     r.Sec,
			Text:      txt,
		})
	}
	if len(out) == 0 {
		return nil, "", fmt.Errorf("查無此節經文")
	}
	return out, parsed.VName, nil
}

func searchOfflineBible(keyword string, limit int) ([]BibleVerse, error) {
	if err := offlineBible.load(); err != nil {
		return nil, err
	}
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return nil, nil
	}
	kwLower := strings.ToLower(kw)
	isASCII := true
	for _, r := range kw {
		if r > 127 {
			isASCII = false
			break
		}
	}
	if limit <= 0 || limit > 80 {
		limit = 40
	}
	var results []BibleVerse
	for _, b := range bibleBooks {
		chs, ok := offlineBible.cuv[b.Code]
		if !ok {
			continue
		}
		kjvChs := offlineBible.kjv[b.Code]
		for chIdx, verses := range chs {
			for vIdx, txt := range verses {
				matched := false
				if isASCII {
					if chIdx < len(kjvChs) && vIdx < len(kjvChs[chIdx]) {
						if strings.Contains(strings.ToLower(kjvChs[chIdx][vIdx]), kwLower) {
							matched = true
						}
					}
				} else {
					if strings.Contains(txt, kw) {
						matched = true
					}
				}
				if matched {
					var en string
					if chIdx < len(kjvChs) && vIdx < len(kjvChs[chIdx]) {
						en = kjvChs[chIdx][vIdx]
					}
					results = append(results, BibleVerse{
						BookCode:  b.Code,
						BookName:  b.Name,
						BookShort: b.Short,
						Chapter:   chIdx + 1,
						Verse:     vIdx + 1,
						Text:      strings.TrimSpace(txt),
						TextEn:    strings.TrimSpace(en),
					})
					if len(results) >= limit {
						return results, nil
					}
				}
			}
		}
	}
	return results, nil
}

func getChapterVerseCount(bookCode string, chap int) int {
	if err := offlineBible.load(); err != nil {
		return 0
	}
	chs, ok := offlineBible.cuv[strings.ToLower(bookCode)]
	if !ok || chap < 1 || chap > len(chs) {
		return 0
	}
	return len(chs[chap-1])
}
