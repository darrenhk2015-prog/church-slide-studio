package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type SavedSlide struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	FontSize  int    `json:"fontSize"`
	BgColor   string `json:"bg"`
	TextColor string `json:"tc"`
	CreatedAt string `json:"createdAt"`
}

type LocalStore struct {
	mu      sync.Mutex
	dataDir string
}

var store *LocalStore

func initLocalStore() *LocalStore {
	dir := resolveDataDir()
	_ = os.MkdirAll(dir, 0755)
	store = &LocalStore{dataDir: dir}
	return store
}

func resolveDataDir() string {
	// Prefer a portable folder next to the executable (ideal for church USB drives)
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		testDir := filepath.Join(exeDir, "data")
		if err := os.MkdirAll(testDir, 0755); err == nil {
			probe := filepath.Join(testDir, ".write_test")
			if err := os.WriteFile(probe, []byte("ok"), 0644); err == nil {
				_ = os.Remove(probe)
				return testDir
			}
		}
	}
	// Fallback to user config directory (%APPDATA% on Windows, ~/Library/Application Support on macOS)
	if cfg, err := os.UserConfigDir(); err == nil {
		return filepath.Join(cfg, "ChurchSlideStudio")
	}
	return filepath.Join(os.TempDir(), "ChurchSlideStudio")
}

func (s *LocalStore) logMsg(level, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), level, msg)
	f, err := os.OpenFile(filepath.Join(s.dataDir, "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}

func (s *LocalStore) savedSlidesPath() string {
	return filepath.Join(s.dataDir, "saved_slides.json")
}

func (s *LocalStore) deckPath() string {
	return filepath.Join(s.dataDir, "current_deck.json")
}

func (s *LocalStore) listSaved() ([]SavedSlide, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readSavedLocked()
}

func (s *LocalStore) readSavedLocked() ([]SavedSlide, error) {
	b, err := os.ReadFile(s.savedSlidesPath())
	if os.IsNotExist(err) {
		return []SavedSlide{}, nil
	}
	if err != nil {
		return nil, err
	}
	var items []SavedSlide
	if err := json.Unmarshal(b, &items); err != nil {
		return []SavedSlide{}, nil
	}
	return items, nil
}

func (s *LocalStore) saveSlide(item SavedSlide) (SavedSlide, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items, _ := s.readSavedLocked()
	var maxID int64
	for _, it := range items {
		if it.ID > maxID {
			maxID = it.ID
		}
	}
	item.ID = maxID + 1
	item.CreatedAt = time.Now().Format("2006-01-02 15:04:05")
	// Prepend newest first
	items = append([]SavedSlide{item}, items...)
	b, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return item, err
	}
	if err := os.WriteFile(s.savedSlidesPath(), b, 0644); err != nil {
		return item, err
	}
	return item, nil
}

func (s *LocalStore) deleteSaved(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	items, _ := s.readSavedLocked()
	filtered := make([]SavedSlide, 0, len(items))
	for _, it := range items {
		if it.ID != id {
			filtered = append(filtered, it)
		}
	}
	b, err := json.MarshalIndent(filtered, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.savedSlidesPath(), b, 0644)
}

func (s *LocalStore) saveDeck(raw json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.WriteFile(s.deckPath(), raw, 0644)
}

func (s *LocalStore) loadDeck() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.deckPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	return b, err
}
