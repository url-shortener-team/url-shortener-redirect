package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestBumpFor(t *testing.T) {
	cases := []struct {
		title, body string
		want        Bump
	}{
		{"feat: add metrics", "", BumpMinor},
		{"feat(http): add metrics", "", BumpMinor},
		{"fix: close spec gaps", "", BumpPatch},
		{"perf(events): batch confirms", "", BumpPatch},
		{"refactor: split handler", "", BumpPatch},
		{"chore: bump dependencies", "", BumpPatch},
		{"docs: update readme", "", BumpNone},
		{"test: add cases", "", BumpNone},
		{"ci: add release", "", BumpNone},
		{"build: add compose", "", BumpNone},
		{"style: gofmt", "", BumpNone},
		{"feat!: drop HEAD support", "", BumpMajor},
		{"fix(http)!: change status", "", BumpMajor},
		{"docs!: rewrite contract", "", BumpMajor},
		{"feat: x", "Text\n\nBREAKING CHANGE: event schema v2", BumpMajor},
		{"fix: x", "BREAKING-CHANGE: removed variable", BumpMajor},
		{"fix: x", "line\r\nBREAKING CHANGE: windows newlines\r\n", BumpMajor},
		// A mention is not a footer: it must start a line and have a description.
		{"fix: x", "no BREAKING CHANGE: here", BumpPatch},
		{"fix: x", "BREAKING CHANGE:", BumpPatch},
		{"fix: x", "BREAKING CHANGE:   ", BumpPatch},
		{"fix: x", "breaking change: lower case", BumpPatch},
	}
	for _, c := range cases {
		got, err := BumpFor(c.title, c.body)
		if err != nil {
			t.Errorf("%q: %v", c.title, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q / %q: got %s, want %s", c.title, c.body, got, c.want)
		}
	}
}

func TestBumpForInvalidTitle(t *testing.T) {
	for _, title := range []string{"", "Add metrics", "feat:add", "feat: add.", "Feat: add", "feature: add", "feat(HTTP): add", "feat: "} {
		if _, err := BumpFor(title, ""); err == nil {
			t.Errorf("%q: want error", title)
		}
	}
}

func TestParseTagAndNext(t *testing.T) {
	cases := []struct {
		latest string
		bump   Bump
		want   string
	}{
		{"", BumpMinor, "0.1.0"},
		{"", BumpPatch, "0.0.1"},
		{"", BumpMajor, "1.0.0"},
		{"v0.3.2", BumpPatch, "0.3.3"},
		{"v0.3.2", BumpMinor, "0.4.0"},
		{"v0.3.2", BumpMajor, "1.0.0"},
		{"v1.9.9", BumpMinor, "1.10.0"},
	}
	for _, c := range cases {
		v, err := ParseTag(c.latest)
		if err != nil {
			t.Fatalf("%q: %v", c.latest, err)
		}
		if got := v.Next(c.bump).String(); got != c.want {
			t.Errorf("%q + %s = %s, want %s", c.latest, c.bump, got, c.want)
		}
	}
	for _, bad := range []string{"0.1.0", "v1.2", "v01.2.3", "v1.2.3-rc.1", "v1.2.3 "} {
		if _, err := ParseTag(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name, latest, pr, want string
	}{
		{"minor", "v0.3.0", `{"title":"feat: add metrics","body":null}`, `{"bump":"minor","version":"0.4.0","tag":"v0.4.0"}`},
		{"first release", "", `{"title":"fix: x","body":""}`, `{"bump":"patch","version":"0.0.1","tag":"v0.0.1"}`},
		{"no bump", "v0.3.0", `{"title":"docs: x","body":"BREAKING CHANGE mentioned"}`, `{"bump":"none","version":"","tag":""}`},
		{"major from body", "v0.3.0", `{"title":"feat: x","body":"BREAKING CHANGE: new schema"}`, `{"bump":"major","version":"1.0.0","tag":"v1.0.0"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run([]string{"next", "-latest", c.latest, "-pr", write(c.name+".json", c.pr)}, &out); err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(out.String()); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}

	for name, args := range map[string][]string{
		"no command":    {},
		"no pr":         {"next"},
		"missing file":  {"next", "-pr", filepath.Join(dir, "absent.json")},
		"bad title":     {"next", "-pr", write("bad.json", `{"title":"Add stuff"}`)},
		"no title":      {"next", "-pr", write("notitle.json", `{"body":"x"}`)},
		"bad latest":    {"next", "-latest", "1.0.0", "-pr", write("ok.json", `{"title":"feat: x"}`)},
		"invalid json":  {"next", "-pr", write("invalid.json", `{`)},
		"unknown flags": {"next", "-x"},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// TestTitleRuleMatchesPRCheck keeps the title rule in sync with the PR title
// check of .github/workflows/pr-title.yaml.
func TestTitleRuleMatchesPRCheck(t *testing.T) {
	wf, err := os.ReadFile("../../.github/workflows/pr-title.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`pattern='([^']+)'`).FindSubmatch(wf)
	if m == nil {
		t.Fatal("pattern not found in pr-title.yaml")
	}
	check := regexp.MustCompile(string(m[1]))
	for _, title := range []string{
		"feat: add", "fix(http)!: x", "docs: a b c", "ci(release): y",
		"", "Feat: add", "feat: add.", "feat:add", "feat(HTTP): x", "wip: x", "feat: ", "feat:  x",
	} {
		_, err := BumpFor(title, "")
		if got, want := err == nil, check.MatchString(title); got != want {
			t.Errorf("%q: release accepts=%v, PR check accepts=%v", title, got, want)
		}
	}
}
