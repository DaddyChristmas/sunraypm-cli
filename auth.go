// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func openBrowser(address string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", address).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	}
	return exec.Command("xdg-open", address).Start()
}

type signIn struct{ token, spaceID, email string }

const signedInPage = `<!DOCTYPE html><html><head><title>sunRayPM CLI Authenticated</title><style>body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;background:#0f172a;color:#f8fafc;display:flex;align-items:center;justify-content:center;height:100vh;margin:0}.card{background:#1e293b;padding:40px;border-radius:16px;border:1px solid #334155;text-align:center;box-shadow:0 20px 25px -5px rgba(0,0,0,0.5);max-width:420px}h1{color:#f59e0b;margin-bottom:8px}p{color:#94a3b8;font-size:14px}.badge{display:inline-block;background:rgba(34,197,94,0.15);color:#22c55e;padding:6px 12px;border-radius:20px;font-weight:bold;font-size:13px;margin:16px 0}</style></head><body><div class="card"><h1>sunRayPM</h1><div class="badge">[OK] Successfully Authenticated</div><p>Your terminal session is now connected to sunRayPM.</p><p style="margin-top:24px;font-size:12px;color:#64748b">You can safely close this window.</p></div></body></html>`

// receiveSignIn answers the browser when it returns from the web app. Calls without the state of
// this sign-in are refused and do not end it: any page or program on this computer could make them.
func receiveSignIn(state string, received chan<- signIn) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != state || query.Get("token") == "" {
			http.Error(w, "This sign-in is not valid.", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, signedInPage)
		select {
		case received <- signIn{query.Get("token"), query.Get("space_id"), query.Get("email")}:
		default: // already signed in
		}
	})
	return mux
}

func handleLogin(cfg *Config, pctx *PathContext) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fail("Waiting for the browser: %v", err)
		return
	}
	webURL := "https://sunraypm.com"
	if strings.Contains(cfg.BaseURL, "localhost") || strings.Contains(cfg.BaseURL, "127.0.0.1") {
		webURL = "http://localhost:5173"
	}
	state, received := rand.Text(), make(chan signIn, 1)
	server := &http.Server{Handler: receiveSignIn(state, received), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()

	address := fmt.Sprintf("%s/cli-auth?callback_port=%d&state=%s", webURL, listener.Addr().(*net.TCPAddr).Port, url.QueryEscape(state))
	fmt.Printf("Sign in with your browser. If it does not open, go to:\n%s\n\n", paint(colorCyan, address))
	_ = openBrowser(address)

	select {
	case result := <-received:
		cfg.Token = result.token
		cfg.SpaceID = firstNonEmpty(result.spaceID, cfg.SpaceID)
		cfg.UserEmail = firstNonEmpty(result.email, cfg.UserEmail)
	case <-time.After(3 * time.Minute):
		fail("Nobody signed in within 3 minutes. Please try again.")
		return
	}
	forgetTasks()
	_ = enterStoredSpace(*cfg, pctx)
	if pctx.ActiveSpace == nil {
		cfg.SpaceID = "" // of another account
		if spaces, err := fetchAllSpaces(*cfg); err == nil && len(spaces) > 0 {
			pctx.ActiveSpace, cfg.SpaceID = &spaces[0], spaces[0].ID
		}
	}
	if err := saveConfig(*cfg); err != nil {
		fail("Saving the sign-in: %v", err)
		return
	}
	done("Signed in%s", map[bool]string{true: "", false: " as " + cfg.UserEmail}[cfg.UserEmail == ""])
	if pctx.ActiveSpace != nil {
		fmt.Printf("     Workspace: %s\n", pctx.ActiveSpace.Name)
	}
}

func handleLogout(cfg *Config, pctx *PathContext) {
	_ = os.Remove(getConfigFile())
	if home, err := os.UserHomeDir(); err == nil { // where older versions kept it
		_ = os.Remove(filepath.Join(home, ".sunray", "config.json"))
		_ = os.Remove(filepath.Join(home, ".sunray"))
	}
	cfg.Token, cfg.SpaceID, cfg.UserEmail = "", "", ""
	*pctx = PathContext{}
	forgetTasks()
	done("Signed out. The saved sign-in was removed from this computer.")
}

func handleStatus(cfg Config, pctx *PathContext) {
	fmt.Printf("  Version    %s\n  Server     %s\n", AppVersion, cfg.BaseURL)
	if cfg.Token == "" {
		fmt.Println("  Account    not signed in, run `login`")
		return
	}
	fmt.Printf("  Account    %s\n", firstNonEmpty(cfg.UserEmail, "signed in"))
	if pctx.ActiveSpace == nil {
		if err := enterStoredSpace(cfg, pctx); err != nil {
			fail("%v", err)
			return
		}
	}
	fmt.Printf("  Location   %s\n", pctx.Breadcrumb())
}

func handlePing(cfg Config) {
	start := time.Now()
	if _, err := fetchAllSpaces(cfg); err != nil {
		fail("%v", err)
		return
	}
	done("%s answered in %d ms", cfg.BaseURL, time.Since(start).Milliseconds())
}

// ─── UPDATE ─────────────────────────────────────────────────────────────────

const latestRelease = "https://api.github.com/repos/DaddyChristmas/sunraypm-cli/releases/latest"

type releaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"` // "sha256:..."
}

// isNewer compares versions like v0.10.1. One that cannot be read is never newer.
func isNewer(version, current string) bool {
	read := func(text string) (parts [3]int, ok bool) {
		numbers := strings.Split(strings.TrimPrefix(text, "v"), ".")
		if len(numbers) != 3 {
			return parts, false
		}
		for i, number := range numbers {
			value, err := strconv.Atoi(number)
			if err != nil {
				return parts, false
			}
			parts[i] = value
		}
		return parts, true
	}
	a, okA := read(version)
	b, okB := read(current)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func handleUpdate() {
	fmt.Printf("This is %s. Looking for a newer version...\n", AppVersion)
	client := &http.Client{Timeout: 3 * time.Minute}
	data, err := download(client, latestRelease)
	if err != nil {
		fail("Looking for updates: %v", err)
		return
	}
	var release struct {
		Version string         `json:"tag_name"`
		Assets  []releaseAsset `json:"assets"`
	}
	if err := json.Unmarshal(data, &release); err != nil {
		fail("Looking for updates: %v", err)
		return
	}
	if !isNewer(release.Version, AppVersion) {
		done("You have the latest version.")
		return
	}
	name := fmt.Sprintf("sunray-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, asset := range release.Assets {
		if asset.Name != name {
			continue
		}
		program, err := download(client, asset.URL)
		if err == nil {
			err = checkDigest(program, asset.Digest)
		}
		if err == nil {
			err = replaceProgram(program)
		}
		if err != nil {
			fail("Updating to %s: %v", release.Version, err)
			return
		}
		done("Updated to %s. Start the program again to use it.", release.Version)
		return
	}
	fail("%s has no program for %s on %s.", release.Version, runtime.GOOS, runtime.GOARCH)
}

func download(client *http.Client, address string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "sunraypm-cli")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered with status %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func checkDigest(program []byte, digest string) error {
	want, ok := strings.CutPrefix(digest, "sha256:")
	if !ok {
		return fmt.Errorf("the release has no checksum to compare with")
	}
	if sum := sha256.Sum256(program); hex.EncodeToString(sum[:]) != want {
		return fmt.Errorf("the download does not match its checksum")
	}
	return nil
}

// replaceProgram writes the new program beside the old one first, so that an interrupted update
// leaves one that works. A running program can be renamed everywhere, but not overwritten.
func replaceProgram(program []byte) error {
	path, err := os.Executable()
	if err != nil {
		return err
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return err
	}
	fresh, old := path+".new", path+".old"
	if err := os.WriteFile(fresh, program, 0o755); err != nil {
		return err
	}
	_ = os.Remove(old)
	if err := os.Rename(path, old); err != nil {
		_ = os.Remove(fresh)
		return err
	}
	if err := os.Rename(fresh, path); err != nil {
		_ = os.Rename(old, path)
		return err
	}
	_ = os.Remove(old) // Windows keeps it until the next update
	return nil
}
