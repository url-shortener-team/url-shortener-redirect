// Command release computes the next version of the service from the title
// and body of a merged pull request (Conventional Commits) and the latest
// version tag. It is run by CI after a merge into main; see
// docs/versioning.md. It does not call GitHub or Git itself.
//
// Usage:
//
//	release next -latest v0.3.0 -pr pr.json
//
// pr.json is a GitHub pull request object ({"title": ..., "body": ...}).
// The output is one line of JSON: {"bump":"minor","version":"0.4.0","tag":"v0.4.0"};
// bump "none" means no release (version and tag are empty).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Bump is the kind of version increment.
type Bump int

// Bumps in increasing order of significance.
const (
	BumpNone Bump = iota
	BumpPatch
	BumpMinor
	BumpMajor
)

func (b Bump) String() string {
	return [...]string{"none", "patch", "minor", "major"}[b]
}

// titlePattern matches `type(scope)!: description`, the same rule as the
// PR title check in .github/workflows/pr-title.yaml.
var titlePattern = regexp.MustCompile(`^(feat|fix|perf|refactor|chore|docs|test|ci|build|style)(\([a-z0-9-]+\))?(!)?: [^ .](.*[^.])?$`)

// breakingFooter is a BREAKING CHANGE footer with a description on its line.
var breakingFooter = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE: *\S`)

// BumpFor returns the bump for a merged pull request.
func BumpFor(title, body string) (Bump, error) {
	m := titlePattern.FindStringSubmatch(title)
	if m == nil {
		return BumpNone, fmt.Errorf("pull request title %q is not a Conventional Commits title", title)
	}
	if m[3] == "!" || breakingFooter.MatchString(strings.ReplaceAll(body, "\r\n", "\n")) {
		return BumpMajor, nil
	}
	switch m[1] {
	case "feat":
		return BumpMinor, nil
	case "fix", "perf", "refactor", "chore":
		return BumpPatch, nil
	default: // docs, test, ci, build, style
		return BumpNone, nil
	}
}

// Version is a SemVer core version.
type Version struct{ Major, Minor, Patch int }

var tagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// ParseTag parses "vX.Y.Z"; an empty string means no release yet (0.0.0).
func ParseTag(tag string) (Version, error) {
	if tag == "" {
		return Version{}, nil
	}
	m := tagPattern.FindStringSubmatch(tag)
	if m == nil {
		return Version{}, fmt.Errorf("tag %q is not vX.Y.Z", tag)
	}
	var v [3]int
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return Version{}, fmt.Errorf("tag %q: %w", tag, err)
		}
		v[i] = n
	}
	return Version{v[0], v[1], v[2]}, nil
}

// Next applies a bump.
func (v Version) Next(b Bump) Version {
	switch b {
	case BumpMajor:
		return Version{v.Major + 1, 0, 0}
	case BumpMinor:
		return Version{v.Major, v.Minor + 1, 0}
	case BumpPatch:
		return Version{v.Major, v.Minor, v.Patch + 1}
	default:
		return v
	}
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Result is the JSON output of `release next`.
type Result struct {
	Bump    string `json:"bump"`
	Version string `json:"version"`
	Tag     string `json:"tag"`
}

// next computes the release for a pull request read from r.
func next(latest string, r io.Reader) (Result, error) {
	var pr struct {
		Title *string `json:"title"`
		Body  *string `json:"body"`
	}
	if err := json.NewDecoder(r).Decode(&pr); err != nil {
		return Result{}, fmt.Errorf("decode pull request: %w", err)
	}
	if pr.Title == nil {
		return Result{}, errors.New("pull request has no title")
	}
	body := ""
	if pr.Body != nil { // GitHub sends null for an empty description
		body = *pr.Body
	}
	bump, err := BumpFor(*pr.Title, body)
	if err != nil {
		return Result{}, err
	}
	if bump == BumpNone {
		return Result{Bump: bump.String()}, nil
	}
	cur, err := ParseTag(latest)
	if err != nil {
		return Result{}, err
	}
	v := cur.Next(bump)
	return Result{Bump: bump.String(), Version: v.String(), Tag: "v" + v.String()}, nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "next" {
		return errors.New("usage: release next -latest vX.Y.Z -pr pr.json")
	}
	fs := flag.NewFlagSet("next", flag.ContinueOnError)
	latest := fs.String("latest", "", "latest version tag (empty if none)")
	prPath := fs.String("pr", "", "file with the merged pull request JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *prPath == "" {
		return errors.New("-pr is required")
	}
	f, err := os.Open(*prPath)
	if err != nil {
		return fmt.Errorf("open pull request: %w", err)
	}
	defer func() { _ = f.Close() }()
	res, err := next(*latest, f)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(res)
}
