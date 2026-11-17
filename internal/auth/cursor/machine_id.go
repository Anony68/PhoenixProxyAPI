package cursor

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Ported from OmniRoute src/shared/utils/machineId.ts (getConsistentMachineId).

const machineCommandTimeout = 5 * time.Second

var (
	rawMachineIDOnce sync.Once
	rawMachineIDVal  string
	// runMachineCommand is a test seam for the OS id commands.
	runMachineCommand = func(name string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), machineCommandTimeout)
		defer cancel()
		out, err := exec.CommandContext(ctx, name, args...).Output()
		return string(out), err
	}
	readMachineFile = os.ReadFile
	machineHostname = os.Hostname
	machineGOOS     = runtime.GOOS
)

// parseWindowsMachineGUID extracts MachineGuid from `REG QUERY` output.
func parseWindowsMachineGUID(out string) string {
	parts := strings.SplitN(out, "REG_SZ", 2)
	if len(parts) < 2 {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(parts[1]), ""))
}

// parseMacPlatformUUID extracts IOPlatformUUID from `ioreg` output.
func parseMacPlatformUUID(out string) string {
	parts := strings.SplitN(out, "IOPlatformUUID", 2)
	if len(parts) < 2 {
		return ""
	}
	line := strings.SplitN(parts[1], "\n", 2)[0]
	line = strings.NewReplacer("=", "", "\"", "").Replace(line)
	return strings.ToLower(strings.Join(strings.Fields(line), ""))
}

// rawMachineID tries, in order: Windows MachineGuid, macOS IOPlatformUUID,
// Linux machine-id files, the hostname, then "unknown-machine".
func rawMachineID() string {
	if machineGOOS == "windows" {
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot == "" {
			sysRoot = os.Getenv("windir")
		}
		if sysRoot == "" {
			sysRoot = `C:\Windows`
		}
		regPath := filepath.Join(sysRoot, "System32", "REG.exe")
		if out, err := runMachineCommand(regPath, "QUERY", `HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid"); err == nil {
			if id := parseWindowsMachineGUID(out); len(id) > 8 {
				return id
			}
		}
	}
	if machineGOOS == "darwin" {
		if out, err := runMachineCommand("ioreg", "-rd1", "-c", "IOPlatformExpertDevice"); err == nil {
			if id := parseMacPlatformUUID(out); len(id) > 8 {
				return id
			}
		}
	}
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if data, err := readMachineFile(path); err == nil {
			if id := strings.ToLower(strings.TrimSpace(string(data))); len(id) > 8 {
				return id
			}
		}
	}
	if host, err := machineHostname(); err == nil && host != "" {
		return strings.ToLower(host)
	}
	if out, err := runMachineCommand("hostname"); err == nil {
		if id := strings.ToLower(strings.TrimSpace(out)); id != "" {
			return id
		}
	}
	return "unknown-machine"
}

// hashMachineID returns the first 16 hex chars of sha256(raw + salt).
func hashMachineID(raw, salt string) string {
	sum := sha256.Sum256([]byte(raw + salt))
	return fmt.Sprintf("%x", sum[:8])
}

// LocalMachineID returns OmniRoute's consistent machine id: sha256 of the OS
// machine id plus MACHINE_ID_SALT (default "endpoint-proxy-salt"), 16 hex chars.
// The raw id is read once per process and never leaves the host.
func LocalMachineID() string {
	rawMachineIDOnce.Do(func() { rawMachineIDVal = rawMachineID() })
	salt := os.Getenv("MACHINE_ID_SALT")
	if salt == "" {
		salt = "endpoint-proxy-salt"
	}
	return hashMachineID(rawMachineIDVal, salt)
}
