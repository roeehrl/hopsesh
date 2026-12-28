package antigravity

import (
	"bytes"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/core/rewrite"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

// A conversation moved to a Windows machine names its folders by URIs that are URIs there,
// and by the same ones as before once it is back.
func TestFolderURIsBetweenSystems(t *testing.T) {
	text := func(s string, maps []agent.Mapping) string {
		t.Helper()
		var out bytes.Buffer
		if _, err := rewrite.Text(strings.NewReader(s), &out, maps); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for _, tc := range []struct{ posix, windows, uri, windowsURI string }{
		{"/Users/a/src/app", `D:\a\app`, "file:///Users/a/src/app", "file:///D:/a/app"},
		{"/home/a/my app", `C:\Users\a\my app`, "file:///home/a/my%20app", "file:///C:/Users/a/my%20app"},
		{"/home/a/my app", `C:\Users\a\my app`, "file:///home/a/my app", "file:///C:/Users/a/my app"},
		{"/Users/a/έργο", `D:\έργο`, "file:///Users/a/%CE%AD%CF%81%CE%B3%CE%BF", "file:///D:/%CE%AD%CF%81%CE%B3%CE%BF"},
		{"/Users/a/έργο", `D:\έργο`, "file:///Users/a/έργο", "file:///D:/έργο"},
		{"/Users/a/app", `C:\my app`, "file:///Users/a/app", "file:///C:/my%20app"},
	} {
		there := pathMappings([]agent.Mapping{{From: tc.posix, To: tc.windows, ToSep: `\`}})
		back := pathMappings([]agent.Mapping{{From: tc.windows, To: tc.posix, ToSep: "/"}})
		for _, c := range []struct{ in, want string }{
			{tc.uri, tc.windowsURI},
			{tc.uri + "/cmd/main.go", tc.windowsURI + "/cmd/main.go"},
			{"see " + tc.posix + "/cmd/main.go", "see " + tc.windows + `\cmd\main.go`},
		} {
			got := text(c.in, there)
			if got != c.want {
				t.Errorf("to Windows: %q became %q, want %q", c.in, got, c.want)
			}
			if home := text(got, back); home != c.in {
				t.Errorf("and back: %q became %q, want %q", got, home, c.in)
			}
		}
		// What hopsesh wrote before comes home right too.
		if home := text("file://"+tc.windows, back); home != "file://"+tc.posix {
			t.Errorf("an old copy came home as %q", home)
		}
	}
}

// windowsPaths is a fake machine whose paths are Windows ones.
type windowsPaths struct{ *agenttest.FakeHost }

func (windowsPaths) Path() agent.Path { return agent.WindowsPath{} }

func TestURIPathOnWindows(t *testing.T) {
	h := windowsPaths{agenttest.NewFakeHost("/home/a")}
	for uri, want := range map[string]string{
		"file:///D:/a/my%20app": `D:\a\my app`,
		`file://D:\a\my app`:    `D:\a\my app`,
		"https://example.com/a": "",
	} {
		if got := uriPath(h, uri); got != want {
			t.Errorf("%s is %q, want %q", uri, got, want)
		}
	}
}
