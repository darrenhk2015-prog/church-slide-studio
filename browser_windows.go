//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
)

func openAppWindow(targetURL string) {
	// Use a dedicated app profile dir so Edge/Chrome Guest mode or first-run dialogs
	// never swallow the --app window on church PCs or fresh Windows installs.
	profileDir := filepath.Join(store.dataDir, "app_profile")
	_ = os.MkdirAll(profileDir, 0755)

	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("LocalAppData"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LocalAppData"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, bin := range candidates {
		if bin == "" {
			continue
		}
		if _, err := os.Stat(bin); err == nil {
			cmd := exec.Command(bin,
				"--user-data-dir="+profileDir,
				"--no-first-run",
				"--no-default-browser-check",
				"--app="+targetURL,
				"--window-size=1380,880",
			)
			if err := cmd.Start(); err == nil {
				return
			}
		}
	}
	// Fallback: open in default Windows browser
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", targetURL)
	_ = cmd.Start()
}
