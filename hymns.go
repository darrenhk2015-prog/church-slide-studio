package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type Hymn struct {
	ID          string `json:"id"`
	VolumeID    string `json:"volumeId"`
	VolumeLabel string `json:"volumeLabel"`
	Code        string `json:"code"`
	Number      string `json:"number"`
	Title       string `json:"title"`
	Lyrics      string `json:"lyrics"`
	CleanLyrics string `json:"cleanLyrics"`
	SourceURL   string `json:"sourceUrl"`
	OldRef      string `json:"oldRef,omitempty"`
	Section     string `json:"section,omitempty"`

	// Precomputed lowercase search helpers
	codeNorm   string
	oldRefNorm string
	titleLower string
	cleanLower string
}

type HymnSummary struct {
	ID          string `json:"id"`
	VolumeID    string `json:"volumeId"`
	VolumeLabel string `json:"volumeLabel"`
	Code        string `json:"code"`
	Number      string `json:"number"`
	Title       string `json:"title"`
	OldRef      string `json:"oldRef,omitempty"`
	Section     string `json:"section,omitempty"`
	Snippet     string `json:"snippet"`
}

type HymnVolume struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

type crossrefFile map[string]struct {
	Catalog struct {
		Sections []struct {
			Label   string `json:"label"`
			Entries []struct {
				Number int    `json:"number"`
				Title  string `json:"title"`
				OldRef string `json:"oldRef"`
			} `json:"entries"`
		} `json:"sections"`
	} `json:"catalog"`
}

type HymnStore struct {
	once    sync.Once
	err     error
	hymns   []Hymn
	byID    map[string]*Hymn
	byCode  map[string]*Hymn
	volumes []HymnVolume
}

var churchHymns HymnStore

func volumeLabelFor(volID string) string {
	switch volID {
	case "s1":
		return "合訂本 1 (S1)"
	case "s2":
		return "合訂本 2 (S2)"
	case "worship":
		return "敬拜詩歌"
	case "gospel":
		return "福音詩歌"
	case "children":
		return "兒童詩歌"
	default:
		if n, err := strconv.Atoi(volID); err == nil {
			return fmt.Sprintf("詩歌本第 %d 冊 (H%d)", n, n)
		}
		return volID
	}
}

func volumeSortRank(volID string) int {
	switch volID {
	case "s1":
		return 1
	case "s2":
		return 2
	case "worship":
		return 3
	case "gospel":
		return 4
	case "children":
		return 5
	default:
		if n, err := strconv.Atoi(volID); err == nil {
			return 100 + n
		}
		return 999
	}
}

func normCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	return s
}

func stripBeatMarks(s string) string {
	return strings.ReplaceAll(s, "^", "")
}

func makeSnippet(cleanLyrics string) string {
	lines := strings.Split(cleanLyrics, "\n")
	var picked []string
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if strings.HasPrefix(ln, "詞") || strings.HasPrefix(ln, "曲") {
			continue
		}
		picked = append(picked, ln)
		if len(picked) >= 2 {
			break
		}
	}
	res := strings.Join(picked, " / ")
	r := []rune(res)
	if len(r) > 46 {
		return string(r[:46]) + "…"
	}
	return res
}

func (hs *HymnStore) load() error {
	hs.once.Do(func() {
		var raw []Hymn
		if err := readGzipJSON("assets/data/hymns.json.gz", &raw); err != nil {
			hs.err = fmt.Errorf("載入教會詩歌庫失敗: %w", err)
			return
		}

		// Load optional S1/S2 compiled cross-reference (oldRef + section)
		type refInfo struct {
			oldRef  string
			section string
		}
		crossMap := make(map[string]refInfo) // key: "s1:271"
		var cr crossrefFile
		if err := readGzipJSON("assets/data/hymn-compiled-crossref.json.gz", &cr); err == nil {
			for volKey, data := range cr {
				for _, sec := range data.Catalog.Sections {
					for _, e := range sec.Entries {
						k := fmt.Sprintf("%s:%d", strings.ToLower(volKey), e.Number)
						crossMap[k] = refInfo{oldRef: strings.TrimSpace(e.OldRef), section: strings.TrimSpace(sec.Label)}
					}
				}
			}
		}

		volCounts := make(map[string]int)
		hs.hymns = make([]Hymn, len(raw))
		hs.byID = make(map[string]*Hymn, len(raw))
		hs.byCode = make(map[string]*Hymn, len(raw))

		for i := range raw {
			h := raw[i]
			h.VolumeLabel = volumeLabelFor(h.VolumeID)
			h.CleanLyrics = stripBeatMarks(h.Lyrics)
			if numInt, err := strconv.Atoi(strings.TrimLeft(h.Number, "0")); err == nil && numInt > 0 {
				if info, ok := crossMap[fmt.Sprintf("%s:%d", strings.ToLower(h.VolumeID), numInt)]; ok {
					h.OldRef = info.oldRef
					h.Section = info.section
				}
			}
			h.codeNorm = normCode(h.Code)
			h.oldRefNorm = normCode(h.OldRef)
			h.titleLower = strings.ToLower(h.Title)
			h.cleanLower = strings.ToLower(h.CleanLyrics)

			hs.hymns[i] = h
			volCounts[h.VolumeID]++
		}

		for i := range hs.hymns {
			ptr := &hs.hymns[i]
			hs.byID[ptr.ID] = ptr
			hs.byCode[ptr.codeNorm] = ptr
		}

		vols := make([]HymnVolume, 0, len(volCounts))
		for vid, cnt := range volCounts {
			vols = append(vols, HymnVolume{ID: vid, Label: volumeLabelFor(vid), Count: cnt})
		}
		sort.Slice(vols, func(i, j int) bool {
			ri, rj := volumeSortRank(vols[i].ID), volumeSortRank(vols[j].ID)
			if ri != rj {
				return ri < rj
			}
			return vols[i].ID < vols[j].ID
		})
		hs.volumes = vols
	})
	return hs.err
}

func (hs *HymnStore) listVolumes() ([]HymnVolume, int, error) {
	if err := hs.load(); err != nil {
		return nil, 0, err
	}
	return hs.volumes, len(hs.hymns), nil
}

func (hs *HymnStore) getByIDOrCode(idOrCode string) (*Hymn, error) {
	if err := hs.load(); err != nil {
		return nil, err
	}
	if h, ok := hs.byID[idOrCode]; ok {
		return h, nil
	}
	if h, ok := hs.byCode[normCode(idOrCode)]; ok {
		return h, nil
	}
	return nil, fmt.Errorf("找不到詩歌：%s", idOrCode)
}

func (hs *HymnStore) search(query, vol string, limit int) ([]HymnSummary, int, error) {
	if err := hs.load(); err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	qTrim := strings.TrimSpace(query)
	qLower := strings.ToLower(qTrim)
	qNorm := normCode(qTrim)
	qNumTrim := strings.TrimLeft(qTrim, "0")
	vol = strings.TrimSpace(vol)

	type scored struct {
		h     *Hymn
		score int
	}
	var hits []scored

	for i := range hs.hymns {
		h := &hs.hymns[i]
		if vol != "" && vol != "all" && h.VolumeID != vol {
			continue
		}
		if qTrim == "" {
			hits = append(hits, scored{h: h, score: 1})
			continue
		}
		sc := 0
		numTrim := strings.TrimLeft(h.Number, "0")
		switch {
		case h.codeNorm == qNorm || (h.oldRefNorm != "" && h.oldRefNorm == qNorm):
			sc = 1000
		case h.Number == qTrim || (qNumTrim != "" && numTrim == qNumTrim):
			sc = 850
		case strings.HasPrefix(h.codeNorm, qNorm) || (h.oldRefNorm != "" && strings.HasPrefix(h.oldRefNorm, qNorm)):
			sc = 750
		case h.titleLower == qLower:
			sc = 700
		case strings.Contains(h.titleLower, qLower):
			sc = 500
		case strings.Contains(h.codeNorm, qNorm) || (h.oldRefNorm != "" && strings.Contains(h.oldRefNorm, qNorm)):
			sc = 400
		case strings.Contains(strings.ToLower(h.Section), qLower):
			sc = 250
		case strings.Contains(h.cleanLower, qLower):
			sc = 200
		}
		if sc > 0 {
			hits = append(hits, scored{h: h, score: sc})
		}
	}

	if qTrim != "" {
		sort.SliceStable(hits, func(i, j int) bool {
			if hits[i].score != hits[j].score {
				return hits[i].score > hits[j].score
			}
			ri, rj := volumeSortRank(hits[i].h.VolumeID), volumeSortRank(hits[j].h.VolumeID)
			if ri != rj {
				return ri < rj
			}
			return hits[i].h.Code < hits[j].h.Code
		})
	}

	total := len(hits)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]HymnSummary, 0, len(hits))
	for _, it := range hits {
		h := it.h
		out = append(out, HymnSummary{
			ID:          h.ID,
			VolumeID:    h.VolumeID,
			VolumeLabel: h.VolumeLabel,
			Code:        h.Code,
			Number:      h.Number,
			Title:       h.Title,
			OldRef:      h.OldRef,
			Section:     h.Section,
			Snippet:     makeSnippet(h.CleanLyrics),
		})
	}
	return out, total, nil
}
