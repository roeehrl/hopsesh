package grok

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

var (
	_ agent.AppChecker = (*Module)(nil)
)

const bundleID = "com.todesktop.230313mzl4w4u92"

var (
	plistVersion = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)
	plistID      = regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>` + regexp.QuoteMeta(bundleID) + `</string>`)
)

// detectDesktop identifies Grok Build on macOS (verifying both Info.plist bundle ID and
// product.json displayBrand/cliCommandName so vanilla Cursor is never misidentified).
func detectDesktop(h agent.Host, in *agent.Install) {
	in.OS = h.Facts().OS
	in.Desktop, in.DesktopVersion = "", ""
	in.DesktopWhy = "Grok Build desktop app was not found on this machine"
	if in.OS != "darwin" {
		if (in.OS == "windows" || in.OS == "linux") && h.Facts().DesktopProtocols["cursor"] && in.Present {
			in.Desktop = "Grok Build protocol handler"
			in.DesktopWhy = ""
		}
		return
	}
	for _, app := range desktopApps {
		if !strings.HasPrefix(app, "~/") && !agent.SystemPrograms() {
			continue // tests never read the host's real /Applications
		}
		bundle := agent.Expand(app, h.Facts().Home, nil, h.Path())
		plist, err := h.FS().ReadFile(h.Path().Join(bundle, "Contents", "Info.plist"), 1<<20)
		if err != nil || !plistID.Match(plist) {
			continue
		}
		prodBytes, err := h.FS().ReadFile(h.Path().Join(bundle, "Contents", "Resources", "app", "product.json"), 1<<20)
		if err != nil || !isGrokBuildProduct(prodBytes) {
			continue
		}
		in.Desktop = bundle
		in.DesktopWhy = ""
		if m := plistVersion.FindSubmatch(plist); len(m) == 2 {
			in.DesktopVersion = strings.TrimSpace(string(m[1]))
		}
		return
	}
}

func isGrokBuildProduct(b []byte) bool {
	var p struct {
		DisplayBrand   string `json:"displayBrand"`
		CLICommandName string `json:"cliCommandName"`
		NameDisplay    string `json:"nameDisplay"`
	}
	if json.Unmarshal(b, &p) != nil {
		return false
	}
	return p.DisplayBrand == "grok-build" || p.CLICommandName == "grok-build" || p.NameDisplay == "Grok Build"
}

// CheckApp verifies that opening a Grok Build session in the desktop app is possible.
func (*Module) CheckApp(in agent.Install, key agent.SessionKey, o agent.ResumeOptions) error {
	if in.OS != "darwin" && in.OS != "windows" && in.OS != "linux" {
		return fmt.Errorf("desktop opening for Grok Build is unsupported on %s", in.OS)
	}
	if in.Desktop == "" {
		why := in.DesktopWhy
		if why == "" {
			why = "Grok Build desktop app was not found on this machine"
		}
		return fmt.Errorf("%s", why)
	}
	if in.Profile != nil && !in.Profile.Default {
		return fmt.Errorf("deep links for Grok Build cannot select this account profile")
	}
	if !validSessionID(string(key.Session)) {
		return fmt.Errorf("invalid Grok Build session id %q", key.Session)
	}
	if o.Fork || o.Prompt != "" {
		return fmt.Errorf("desktop opening for Grok Build cannot fork or send a first message")
	}
	return nil
}

func desktopCommand(in agent.Install, key agent.SessionKey) agent.Command {
	u := "cursor://anysphere.cursor-deeplink/agent?id=" + url.QueryEscape(string(key.Session))
	var argv []string
	switch in.OS {
	case "darwin":
		argv = []string{"/usr/bin/open", "-a", in.Desktop, u}
	case "windows":
		argv = []string{"rundll32.exe", "url.dll,FileProtocolHandler", u}
	case "linux":
		argv = []string{"xdg-open", u}
	}
	return agent.Command{Argv: argv, Wait: true}
}

// Account reads the most recently used public account identifier from picker-cache.json
// without reading credentials or tokens.
func (m *Module) Account(_ context.Context, h agent.Host, in agent.Install) (agent.Account, error) {
	acct, ok := readPickerAccount(h, in)
	if !ok {
		return agent.Account{LoggedIn: false}, nil
	}
	return agent.Account{
		LoggedIn: true,
		Key:      acct,
		Person:   acct,
	}, nil
}

// LocalIdentity returns the fast local account fingerprint from picker-cache.json.
func (*Module) LocalIdentity(_ string, _ bool) (agent.OwnerRun, bool) {
	return agent.OwnerRun{}, false
}

func readPickerAccount(h agent.Host, in agent.Install) (string, bool) {
	root := in.Root(rootGrok)
	if root == "" {
		return "", false
	}
	b, err := h.FS().ReadFile(h.Path().Join(root, "build-desktop", "picker-cache.json"), 1<<20)
	if err != nil {
		return "", false
	}
	var pc struct {
		Accounts map[string]struct {
			UsedAtMs int64 `json:"usedAtMs"`
		} `json:"accounts"`
	}
	if json.Unmarshal(b, &pc) != nil {
		return "", false
	}
	bestKey := ""
	bestAt := int64(-1)
	for k, v := range pc.Accounts {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if v.UsedAtMs > bestAt || (v.UsedAtMs == bestAt && k < bestKey) {
			bestKey = k
			bestAt = v.UsedAtMs
		}
	}
	if bestKey == "" {
		return "", false
	}
	return bestKey, true
}
