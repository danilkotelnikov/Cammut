package crawler

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed py/crawler_engine.py
var embeddedCrawlerEngine []byte

//go:embed py/download_engine.py
var embeddedDownloadEngine []byte

// EnsureBundledEngine materializes the embedded crawler_engine.py and download_engine.py into dir
// so standalone Cammut release binaries work out of the box on any VM or localhost without external source trees.
func EnsureBundledEngine(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	crawlerPath := filepath.Join(dir, "crawler_engine.py")
	downloadPath := filepath.Join(dir, "download_engine.py")
	if err := os.WriteFile(crawlerPath, embeddedCrawlerEngine, 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(downloadPath, embeddedDownloadEngine, 0o600); err != nil {
		return "", err
	}
	return crawlerPath, nil
}

func hasCrawlerSitePackages(pyExe string) bool {
	if pyExe == "" {
		return false
	}
	dir := filepath.Dir(pyExe)
	// Windows venv: <venv>/Scripts/python.exe -> <venv>/Lib/site-packages/curl_cffi
	// Windows base: <base>/python.exe -> <base>/Lib/site-packages/curl_cffi
	for _, base := range []string{filepath.Dir(dir), dir} {
		winSP := filepath.Join(base, "Lib", "site-packages")
		if _, err := os.Stat(filepath.Join(winSP, "curl_cffi")); err == nil {
			return true
		}
		if _, err := os.Stat(filepath.Join(winSP, "scrapling")); err == nil {
			return true
		}
		matches, _ := filepath.Glob(filepath.Join(base, "lib", "python3*", "site-packages", "curl_cffi"))
		if len(matches) > 0 {
			return true
		}
		matches2, _ := filepath.Glob(filepath.Join(base, "lib", "python3*", "site-packages", "scrapling"))
		if len(matches2) > 0 {
			return true
		}
	}
	return false
}

func isWindowsAppsStub(p string) bool {
	return runtime.GOOS == "windows" && strings.Contains(strings.ToLower(p), `\microsoft\windowsapps\`)
}

// ResolvePythonExecutable discovers a working Python 3 interpreter across Linux, macOS, and Windows,
// preferring virtualenvs with curl_cffi/scrapling installed and skipping Windows Store app-execution stubs.
func ResolvePythonExecutable(preferred string) string {
	pref := strings.TrimSpace(preferred)
	if pref != "" && !isWindowsAppsStub(pref) {
		if _, err := os.Stat(pref); err == nil {
			return pref
		}
		if lp, err := exec.LookPath(pref); err == nil && !isWindowsAppsStub(lp) {
			return lp
		}
	}

	var candidates []string
	if envPy := strings.TrimSpace(os.Getenv("ARC_WEB_CRAWLER_PYTHON")); envPy != "" {
		candidates = append(candidates, envPy)
	}
	candidates = append(candidates, "/opt/arc-crawler/.venv/bin/python")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".arc", "local-plugins", "arc-web-crawler", ".venv", "Scripts", "python.exe"),
			filepath.Join(home, ".arc", "local-plugins", "arc-web-crawler", ".venv", "bin", "python"),
			filepath.Join(home, "arc-crawler", ".venv", "Scripts", "python.exe"),
			filepath.Join(home, "arc-crawler", ".venv", "bin", "python"),
			filepath.Join(home, "miniforge3", "python.exe"),
			filepath.Join(home, "miniforge3", "bin", "python3"),
			filepath.Join(home, "miniconda3", "python.exe"),
			filepath.Join(home, "miniconda3", "bin", "python3"),
		)
	}
	if lad := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); lad != "" {
		matches, _ := filepath.Glob(filepath.Join(lad, "Programs", "Python", "Python3*", "python.exe"))
		candidates = append(candidates, matches...)
		candidates = append(candidates,
			filepath.Join(lad, "Programs", "Arc Harness", "resources", "runtime", "primary-runtime", "dependencies", "python", "python.exe"),
		)
	}
	for _, name := range []string{"python3", "python"} {
		if lp, err := exec.LookPath(name); err == nil && !isWindowsAppsStub(lp) {
			candidates = append(candidates, lp)
		}
	}

	var existing []string
	for _, c := range candidates {
		if c == "" || isWindowsAppsStub(c) {
			continue
		}
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			existing = append(existing, c)
			if hasCrawlerSitePackages(c) {
				return c
			}
		}
	}
	if len(existing) > 0 {
		return existing[0]
	}
	if runtime.GOOS == "windows" {
		return "python"
	}
	return "python3"
}
