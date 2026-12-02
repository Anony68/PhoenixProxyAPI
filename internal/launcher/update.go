package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// noUpdateEnv skips the update check; the relaunched updated binary sets it to avoid a loop.
const noUpdateEnv = "PHOENIX_NO_UPDATE"

func launcherAssetName() string {
	name := "phoenix-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// autoUpdate replaces this binary with the server's build when their SHA-256 differ, then reruns
// the same command with the new binary. ok is false when nothing was updated and the caller
// should continue; any failure only prints a warning, so an offline server never blocks a run.
func autoUpdate(baseURL string) (exitCode int, ok bool) {
	if os.Getenv(noUpdateEnv) != "" {
		return 0, false
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return 0, false
	}
	// Short connect and header limits keep an unreachable server from delaying the run.
	client := &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		ResponseHeaderTimeout: 5 * time.Second,
	}}
	updated, err := updateBinary(client, baseURL, exe)
	if err != nil {
		fmt.Fprintf(os.Stderr, "phoenix: update skipped: %v\n", err)
		return 0, false
	}
	if !updated {
		return 0, false
	}
	fmt.Fprintln(os.Stderr, "phoenix: launcher updated from", baseURL)
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), noUpdateEnv+"=1")
	if err = cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), true
		}
		fmt.Fprintf(os.Stderr, "phoenix: %v\n", err)
		return 1, true
	}
	return 0, true
}

// updateBinary downloads the server's launcher over exe when the checksums differ.
// A server without a published build (404) is not an error.
func updateBinary(client *http.Client, baseURL, exe string) (bool, error) {
	assetURL := strings.TrimRight(baseURL, "/") + "/launcher/" + launcherAssetName()
	remoteSum, status, err := fetch(client, assetURL+".sha256")
	if err != nil || status == http.StatusNotFound {
		return false, err
	}
	want := strings.TrimSpace(string(remoteSum))
	local, err := os.ReadFile(exe)
	if err != nil {
		return false, err
	}
	if sum := sha256.Sum256(local); hex.EncodeToString(sum[:]) == want {
		return false, nil
	}
	data, status, err := fetch(client, assetURL)
	if err != nil {
		return false, err
	}
	if status != http.StatusOK {
		return false, fmt.Errorf("download: HTTP %d", status)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		return false, errors.New("download: checksum mismatch")
	}
	tmp := exe + ".new"
	if err = os.WriteFile(tmp, data, 0o755); err != nil {
		return false, err
	}
	// Windows cannot overwrite a running .exe but can rename it out of the way.
	old := exe + ".old"
	_ = os.Remove(old)
	if runtime.GOOS == "windows" {
		if err = os.Rename(exe, old); err != nil {
			_ = os.Remove(tmp)
			return false, err
		}
	}
	if err = os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		if runtime.GOOS == "windows" {
			_ = os.Rename(old, exe)
		}
		return false, err
	}
	return true, nil
}

func fetch(client *http.Client, url string) ([]byte, int, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	return data, resp.StatusCode, err
}
