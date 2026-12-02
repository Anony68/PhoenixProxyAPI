package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/managementasset"
	"github.com/gin-gonic/gin"
)

// Launcher binaries are built by scripts/build-launcher.sh into <static>/launcher/.
var (
	launcherFileName = regexp.MustCompile(`^phoenix-((darwin|linux)-(amd64|arm64)|windows-(amd64|arm64)\.exe)(\.sha256)?$`)
	launcherHost     = regexp.MustCompile(`^[A-Za-z0-9.\-:\[\]]+$`)
)

const launcherInstallScript = `#!/bin/sh
# Installs the phoenix launcher (Claude Code through PhoenixProxy).
set -eu
BASE='__BASE__'
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in darwin|linux) ;; *) echo "phoenix: unsupported OS $os" >&2; exit 1 ;; esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "phoenix: unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac
dir="${PHOENIX_INSTALL_DIR:-$HOME/.local/bin}"
mkdir -p "$dir"
curl -fsSL "$BASE/launcher/phoenix-$os-$arch" -o "$dir/phoenix.tmp"
chmod +x "$dir/phoenix.tmp"
mv "$dir/phoenix.tmp" "$dir/phoenix"
echo "phoenix installed to $dir/phoenix"
case ":$PATH:" in *":$dir:"*) ;; *) echo "Add $dir to PATH: export PATH=\"$dir:\$PATH\"" ;; esac
# The launcher keeps the address it was installed from (LAN or VPN) as its default server.
"$dir/phoenix" url "$BASE"
command -v claude >/dev/null 2>&1 || echo "Claude Code not found: npm install -g @anthropic-ai/claude-code"
echo "Run: phoenix help"
`

const launcherInstallPowerShell = `# Installs the phoenix launcher (Claude Code through PhoenixProxy).
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$Base = '__BASE__'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$dir = if ($env:PHOENIX_INSTALL_DIR) { $env:PHOENIX_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\phoenix' }
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$exe = Join-Path $dir 'phoenix.exe'
Invoke-WebRequest -UseBasicParsing "$Base/launcher/phoenix-windows-$arch.exe" -OutFile "$exe.tmp"
Move-Item -Force "$exe.tmp" $exe
Write-Host "phoenix installed to $exe"
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not (($userPath -split ';') -contains $dir)) {
  $newPath = if ($userPath) { "$userPath;$dir" } else { $dir }
  [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
  $env:Path = "$env:Path;$dir"
  Write-Host "Added $dir to the user PATH. Open a new terminal to pick it up elsewhere."
}
# The launcher keeps the address it was installed from (LAN or VPN) as its default server.
& $exe url $Base
if (-not (Get-Command claude -ErrorAction SilentlyContinue)) {
  Write-Host 'Claude Code not found: npm install -g @anthropic-ai/claude-code'
}
Write-Host 'Run: phoenix help'
`

// serveLauncherInstallScript returns the sh (install.sh) or PowerShell (install.ps1) installer that downloads the launcher from this server.
func (s *Server) serveLauncherInstallScript(c *gin.Context) {
	host := c.Request.Host
	if !launcherHost.MatchString(host) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	script, contentType := launcherInstallScript, "text/x-shellscript; charset=utf-8"
	if strings.HasSuffix(c.Request.URL.Path, ".ps1") {
		script, contentType = launcherInstallPowerShell, "text/plain; charset=utf-8"
	}
	c.Data(http.StatusOK, contentType, []byte(strings.Replace(script, "__BASE__", requestBaseURL(c), 1)))
}

// serveLauncherBinary serves a prebuilt launcher binary by allowlisted name. "<name>.sha256"
// returns the binary's hex SHA-256, which the launcher compares with itself to self-update.
func (s *Server) serveLauncherBinary(c *gin.Context) {
	name := c.Param("file")
	if !launcherFileName.MatchString(name) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	binName, wantSum := strings.CutSuffix(name, ".sha256")
	path := filepath.Join(managementasset.StaticDir(s.configFilePath), "launcher", binName)
	if wantSum {
		data, err := os.ReadFile(path)
		if err != nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		sum := sha256.Sum256(data)
		c.String(http.StatusOK, hex.EncodeToString(sum[:]))
		return
	}
	if _, err := os.Stat(path); err != nil {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.FileAttachment(path, name)
}

// launcherAliases lists the Claude Code aliases phoenix may pin.
var launcherAliases = []string{"opus", "sonnet", "haiku", "fable"}

type launcherAlias struct{ Alias, Model, Name string }

// launcherAliasPins resolves claude-code-router.model-aliases; a combo target gets its id and name.
func (s *Server) launcherAliasPins(ctx context.Context) []launcherAlias {
	cfg := s.getConfig()
	if cfg == nil {
		return nil
	}
	svc := combo.Current()
	var out []launcherAlias
	for _, alias := range launcherAliases {
		model := strings.TrimSpace(cfg.ClaudeCodeRouter.ModelAliases[alias])
		if model == "" {
			continue
		}
		name := model
		if svc != nil {
			if item, err := svc.Lookup(ctx, model); err == nil {
				model, name = item.ID, item.Name
			}
		}
		out = append(out, launcherAlias{Alias: alias, Model: model, Name: name})
	}
	return out
}

// serveLauncherConfig returns the alias pins for `phoenix code`.
func (s *Server) serveLauncherConfig(c *gin.Context) {
	aliases := gin.H{}
	for _, p := range s.launcherAliasPins(c.Request.Context()) {
		aliases[p.Alias] = gin.H{"model": p.Model, "name": p.Name}
	}
	c.JSON(http.StatusOK, gin.H{"model_aliases": aliases})
}
