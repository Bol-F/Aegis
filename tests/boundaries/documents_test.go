package boundaries

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	docLink     = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	docHeading  = regexp.MustCompile(`(?m)^#{1,6} (.+)$`)
	docFence    = regexp.MustCompile("(?ms)^```.*?^```")
	linkText    = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	notInAnchor = regexp.MustCompile(`[^\p{L}\p{N}_\- ]`)
	testName    = regexp.MustCompile(`\bTest[A-Z]\w+`)
	testFunc    = regexp.MustCompile(`(?m)^func (Test\w+)\(`)
)

// documents returns the published documents by their path in the repository.
// Other Markdown files in a checkout are notes of its owner.
func documents(t *testing.T) map[string]string {
	t.Helper()
	files := []string{"README.md", "CHANGELOG.md", "CONTRIBUTING.md", "SECURITY.md", "AGENTS.md"}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(name) != ".md" {
			return err
		}
		rel, err := filepath.Rel(root, name)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, name := range files {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = docFence.ReplaceAllString(strings.ReplaceAll(string(content), "\r\n", "\n"), "")
	}
	return out
}

// headings returns the anchors that GitHub gives the headings of a document.
func headings(document string) map[string]bool {
	out := map[string]bool{}
	for _, m := range docHeading.FindAllStringSubmatch(document, -1) {
		text := linkText.ReplaceAllString(m[1], "$1")
		text = notInAnchor.ReplaceAllString(strings.ToLower(strings.TrimSpace(text)), "")
		out[strings.ReplaceAll(text, " ", "-")] = true
	}
	return out
}

// brokenLinks lists the links of one document that lead to no file or heading.
func brokenLinks(name, content string, all map[string]string, exists func(string) bool) []string {
	var broken []string
	for _, m := range docLink.FindAllStringSubmatch(content, -1) {
		file, anchor, _ := strings.Cut(m[1], "#")
		if strings.Contains(m[1], "://") || strings.HasPrefix(m[1], "mailto:") {
			continue
		}
		target := name
		if file != "" {
			target = path.Join(path.Dir(name), file)
		}
		document, known := all[target]
		if !exists(target) || (anchor != "" && known && !headings(document)[anchor]) {
			broken = append(broken, m[1])
		}
	}
	return broken
}

func TestDocumentLinks(t *testing.T) {
	all := documents(t)
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(name)))
		return err == nil
	}
	for name, content := range all {
		for _, link := range brokenLinks(name, content, all, exists) {
			t.Errorf("%s: the link %s leads nowhere", name, link)
		}
	}
}

func TestDocumentLinksNoticeFaults(t *testing.T) {
	all := map[string]string{"docs/A.md": "# One\n\n## P1 — A `b`, c\n", "README.md": ""}
	exists := func(name string) bool { _, ok := all[name]; return ok }
	for link, want := range map[string]int{
		"docs/A.md": 0, "docs/A.md#one": 0, "docs/A.md#p1--a-b-c": 0, "https://example.com/x#y": 0,
		"docs/B.md": 1, "docs/A.md#two": 1, "#missing": 1,
	} {
		if got := brokenLinks("README.md", "[text]("+link+")", all, exists); len(got) != want {
			t.Errorf("%s: %d broken links, want %d", link, len(got), want)
		}
	}
}

// A document that names a test as evidence must name one that exists.
func TestDocumentsNameRealTests(t *testing.T) {
	known := map[string]bool{}
	for _, dir := range []string{"cmd", "internal", "migrations", "tests"} {
		err := filepath.WalkDir(filepath.Join("..", "..", dir), func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(name, "_test.go") {
				return err
			}
			content, err := os.ReadFile(name)
			for _, m := range testFunc.FindAllStringSubmatch(string(content), -1) {
				known[m[1]] = true
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range documents(t) {
		for _, test := range testName.FindAllString(content, -1) {
			if !known[test] {
				t.Errorf("%s names %s, which does not exist", name, test)
			}
		}
	}
}
