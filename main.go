package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

type SyncConfig struct {
	GitHubURL   string
	CodebergURL string
	LocalDir    string
}

type LogWriter struct {
	mu     sync.Mutex
	entry  *widget.Entry
	window fyne.Window
	buf    strings.Builder
}

func (lw *LogWriter) Append(line string) {
	lw.mu.Lock()
	defer lw.mu.Unlock()

	ts := time.Now().Format("15:04:05")
	lw.buf.WriteString(fmt.Sprintf("[%s] %s\n", ts, line))
	text := lw.buf.String()

	if lw.window != nil && lw.entry != nil {
		fyne.Do(func() {
			lw.entry.SetText(text)
			lw.entry.CursorRow = len(strings.Split(text, "\n"))
		})
	}
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %v: %w (%s)", args, err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

func ensureRemote(dir, name, url string) error {
	if _, err := runGit(dir, "remote", "get-url", name); err != nil {
		_, err = runGit(dir, "remote", "add", name, url)
		return err
	}
	_, err := runGit(dir, "remote", "set-url", name, url)
	return err
}

func syncBranches(dir string, log *LogWriter) {
	out, err := runGit(dir, "for-each-ref", "--format=%(refname:short)", "refs/remotes/origin")
	if err != nil {
		log.Append(fmt.Sprintf("BŁĄD odczytu gałęzi origin: %v", err))
		return
	}

	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasSuffix(line, "/HEAD") {
			continue
		}
		branch := strings.TrimPrefix(line, "origin/")

		if _, err := runGit(dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
			if _, err := runGit(dir, "checkout", "-B", branch, "origin/"+branch); err != nil {
				log.Append(fmt.Sprintf("WARN [%s]: checkout z origin nieudany: %v", branch, err))
				continue
			}
		} else {
			if _, err := runGit(dir, "checkout", branch); err != nil {
				log.Append(fmt.Sprintf("WARN [%s]: checkout nieudany: %v", branch, err))
				continue
			}
			if _, err := runGit(dir, "merge", "--ff-only", "origin/"+branch); err != nil {
				if _, err := runGit(dir, "merge", "--no-edit", "origin/"+branch); err != nil {
					_, _ = runGit(dir, "merge", "--abort")
					log.Append(fmt.Sprintf("WARN [%s]: konflikt przy scalaniu z origin: %v", branch, err))
					continue
				}
			}
		}

		cbRef := "codeberg/" + branch
		if _, err := runGit(dir, "show-ref", "--verify", "--quiet", "refs/remotes/"+cbRef); err == nil {
			if _, err := runGit(dir, "merge", "--no-edit", cbRef); err != nil {
				_, _ = runGit(dir, "merge", "--abort")
				log.Append(fmt.Sprintf("WARN [%s]: konflikt między GitHub i Codeberg — pominięto push", branch))
				continue
			}
		}

		if _, err := runGit(dir, "push", "origin", branch); err != nil {
			log.Append(fmt.Sprintf("WARN [%s]: push do origin nieudany: %v", branch, err))
		} else {
			log.Append(fmt.Sprintf("OK [%s]: wypchnięto do origin", branch))
		}

		if _, err := runGit(dir, "push", "codeberg", branch); err != nil {
			log.Append(fmt.Sprintf("WARN [%s]: push do codeberg nieudany: %v", branch, err))
		} else {
			log.Append(fmt.Sprintf("OK [%s]: wypchnięto do codeberg", branch))
		}
	}
}

func SyncOnce(cfg SyncConfig, log *LogWriter) error {
	if strings.TrimSpace(cfg.GitHubURL) == "" || strings.TrimSpace(cfg.CodebergURL) == "" || strings.TrimSpace(cfg.LocalDir) == "" {
		return fmt.Errorf("wypełnij URL GitHuba, URL Codeberga oraz ścieżkę katalogu lokalnego")
	}

	if _, err := os.Stat(filepath.Join(cfg.LocalDir, ".git")); os.IsNotExist(err) {
		log.Append("Klonowanie repozytorium z GitHuba do: " + cfg.LocalDir)
		if err := os.MkdirAll(filepath.Dir(cfg.LocalDir), 0o755); err != nil {
			return err
		}
		if _, err := runGit("", "clone", cfg.GitHubURL, cfg.LocalDir); err != nil {
			return err
		}
	}

	if err := ensureRemote(cfg.LocalDir, "origin", cfg.GitHubURL); err != nil {
		return err
	}
	if err := ensureRemote(cfg.LocalDir, "codeberg", cfg.CodebergURL); err != nil {
		return err
	}

	log.Append("Pobieranie zmian z origin i codeberg...")
	if _, err := runGit(cfg.LocalDir, "fetch", "--all", "--prune"); err != nil {
		return err
	}

	syncBranches(cfg.LocalDir, log)

	_, _ = runGit(cfg.LocalDir, "push", "origin", "--tags")
	_, _ = runGit(cfg.LocalDir, "push", "codeberg", "--tags")
	log.Append("Cykl synchronizacji zakończony.")
	return nil
}

func main() {
	a := app.New()
	w := a.NewWindow("Git Sync — GitHub <-> Codeberg")
	w.Resize(fyne.NewSize(780, 520))

	ghEntry := widget.NewEntry()
	ghEntry.SetPlaceHolder("git@github.com:CTRL-F-0rg3/Veclia_c.git")

	cbEntry := widget.NewEntry()
	cbEntry.SetPlaceHolder("ssh://git@codeberg.org/user/repo.git")

	dirEntry := widget.NewEntry()
	dirEntry.SetPlaceHolder("./repos/Veclia_c")

	if len(os.Args) >= 2 {
		ghEntry.SetText(os.Args[1])
	}
	if len(os.Args) >= 3 {
		cbEntry.SetText(os.Args[2])
	}
	if len(os.Args) >= 4 {
		dirEntry.SetText(os.Args[3])
	}

	logEntry := widget.NewMultiLineEntry()
	logEntry.SetMinRowsVisible(14)

	logger := &LogWriter{
		entry:  logEntry,
		window: w,
	}

	var runMu sync.Mutex
	var syncBtn *widget.Button

	triggerSync := func() {
		go func() {
			if !runMu.TryLock() {
				logger.Append("Synchronizacja już trwa...")
				return
			}
			defer runMu.Unlock()

			if syncBtn != nil {
				fyne.Do(func() { syncBtn.Disable() })
				defer fyne.Do(func() { syncBtn.Enable() })
			}

			cfg := SyncConfig{
				GitHubURL:   strings.TrimSpace(ghEntry.Text),
				CodebergURL: strings.TrimSpace(cbEntry.Text),
				LocalDir:    strings.TrimSpace(dirEntry.Text),
			}

			if err := SyncOnce(cfg, logger); err != nil {
				logger.Append("BŁĄD: " + err.Error())
			}
		}()
	}

	syncBtn = widget.NewButton("Synchronizuj teraz", triggerSync)

	form := container.NewVBox(
		widget.NewLabelWithStyle("Repozytorium GitHub (origin)", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		ghEntry,
		widget.NewLabelWithStyle("Repozytorium Codeberg (codeberg)", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		cbEntry,
		widget.NewLabelWithStyle("Lokalny katalog repozytorium", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		dirEntry,
		syncBtn,
		widget.NewLabel("Logi synchronizacji:"),
	)

	content := container.NewBorder(form, nil, nil, nil, logEntry)
	w.SetContent(content)

	// Automatyczna synchronizacja po odpaleniu, jeśli wszystkie pola są już uzupełnione
	if strings.TrimSpace(ghEntry.Text) != "" && strings.TrimSpace(cbEntry.Text) != "" && strings.TrimSpace(dirEntry.Text) != "" {
		triggerSync()
	}

	w.ShowAndRun()
}
