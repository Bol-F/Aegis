// Package boundaries fails the build when a package reaches something that its
// role does not allow. It reads source files and never runs them.
package boundaries

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/Bol-F/Aegis/"

// shared packages may be imported by every internal package except where a
// narrower rule applies.
var shared = []string{"internal/model", "internal/ports", "internal/strict"}

// allowed lists the project imports of each production package. A package that
// is missing here fails.
var allowed = map[string][]string{
	"internal/model":               {},
	"internal/strict":              {},
	"internal/ports":               {"internal/model"},
	"internal/telemetry":           {},
	"internal/wire":                {"internal/model", "internal/telemetry"},
	"internal/policy/rules":        {},
	"internal/policy":              {"internal/model", "internal/strict", "internal/policy/rules"},
	"internal/review":              shared,
	"internal/evidence":            shared,
	"internal/identity":            shared,
	"internal/postgres":            {"internal/model", "internal/ports"},
	"internal/connectors":          append([]string{"internal/connectors/spec", "internal/connectors/outbound", "internal/connectors/tickets"}, shared...),
	"internal/connectors/spec":     {"internal/model", "internal/ports"},
	"internal/connectors/outbound": append([]string{"internal/connectors/spec"}, shared...),
	"internal/connectors/tickets":  append([]string{"internal/connectors/spec"}, shared...),
	"internal/enforce":             append([]string{"internal/identity", "internal/policy", "internal/policy/rules", "internal/review", "internal/evidence", "internal/telemetry"}, shared...),
	"internal/gateway":             append([]string{"internal/identity", "internal/enforce", "internal/telemetry", "internal/wire"}, shared...),
	"internal/gateway/mcp":         append([]string{"internal/identity", "internal/enforce", "internal/gateway", "internal/telemetry", "internal/wire"}, shared...),
	"internal/manage":              append([]string{"internal/identity", "internal/policy", "internal/policy/rules", "internal/review", "internal/evidence", "internal/telemetry", "internal/wire"}, shared...),
	"cmd/demoagent":                {},
	"migrations":                   {},
}

// composition roots may import any production package.
var roots = []string{"cmd/aegis"}

// pure packages may use only these imports besides project packages.
var pure = map[string][]string{
	"internal/model":        {"strconv", "time", "uuid"},
	"internal/policy":       {"crypto/sha256", "encoding/hex", "errors", "fmt", "regexp", "slices", "strings", "uuid"},
	"internal/policy/rules": {"encoding/json/jsontext", "errors", "fmt", "uuid"},
	"internal/strict":       {"bytes", "encoding/json/jsontext", "encoding/json/v2", "errors", "io"},
	"internal/review":       {"crypto/hmac", "crypto/sha256", "errors", "time", "uuid"},
}

// network lists the packages that may open outbound connections.
var network = []string{"internal/connectors/outbound", "internal/identity", "internal/postgres", "cmd/aegis", "cmd/demoagent"}

type source struct {
	pkg     string
	file    string
	imports []string
	tree    *ast.File
}

func load(t *testing.T, root string, dirs ...string) []source {
	t.Helper()
	var out []source
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			tree, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			s := source{pkg: filepath.ToSlash(filepath.Dir(rel)), file: filepath.ToSlash(rel), tree: tree}
			for _, i := range tree.Imports {
				name, err := strconv.Unquote(i.Path.Value)
				if err != nil {
					return err
				}
				s.imports = append(s.imports, name)
			}
			out = append(out, s)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

var sqlText = regexp.MustCompile(`(?is)^\s*(select\s.+\sfrom|insert\s+into|update\s+\S+\s+set|delete\s+from|truncate|alter\s+table|create\s+(table|role|function)|grant|revoke|with\s+\S+\s+as)\b`)

// check returns every violation in the given sources.
func check(sources []source) []string {
	var out []string
	edges := map[string][]string{}
	for _, s := range sources {
		root := slices.Contains(roots, s.pkg)
		list, known := allowed[s.pkg]
		if !known && !root {
			out = append(out, s.file+": package is not in the import matrix")
		}
		for _, i := range s.imports {
			inside, project := strings.CutPrefix(i, module)
			if project {
				edges[s.pkg] = append(edges[s.pkg], inside)
				if !root && known && !slices.Contains(list, inside) {
					out = append(out, s.file+": may not import "+inside)
				}
				if strings.HasPrefix(inside, "tests/") {
					out = append(out, s.file+": production code imports a test package")
				}
				continue
			}
			if names, ok := pure[s.pkg]; ok && !slices.Contains(names, i) {
				out = append(out, s.file+": pure package may not import "+i)
			}
			if (strings.HasPrefix(i, "github.com/jackc/") || i == "database/sql") && s.pkg != "internal/postgres" {
				out = append(out, s.file+": only storage may use the database driver")
			}
			if i == "os/exec" || i == "plugin" || i == "unsafe" || i == "C" {
				out = append(out, s.file+": may not import "+i)
			}
		}
		ast.Inspect(s.tree, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind == token.STRING && s.pkg != "internal/postgres" {
					if text, err := strconv.Unquote(x.Value); err == nil && sqlText.MatchString(text) {
						out = append(out, s.file+": SQL outside storage")
					}
				}
			case *ast.SelectorExpr:
				pkg, ok := x.X.(*ast.Ident)
				if !ok || slices.Contains(network, s.pkg) {
					return true
				}
				dial := (pkg.Name == "http" && slices.Contains([]string{"DefaultClient", "Get", "Post", "Client", "Transport", "Head", "PostForm"}, x.Sel.Name)) ||
					(pkg.Name == "net" && strings.HasPrefix(x.Sel.Name, "Dial"))
				if dial {
					out = append(out, s.file+": may not open outbound connections")
				}
			}
			return true
		})
	}
	// Management must not reach enforcement or a connector even indirectly.
	seen := map[string]bool{}
	var walk func(string)
	walk = func(p string) {
		if seen[p] {
			return
		}
		seen[p] = true
		for _, next := range edges[p] {
			walk(next)
		}
	}
	walk("internal/manage")
	for p := range seen {
		if p == "internal/enforce" || strings.HasPrefix(p, "internal/connectors") || strings.HasPrefix(p, "internal/gateway") {
			out = append(out, "internal/manage reaches "+p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestImportMatrix(t *testing.T) {
	sources := load(t, filepath.Join("..", ".."), "internal", "cmd", "migrations")
	if len(sources) < 20 {
		t.Fatalf("found only %d source files", len(sources))
	}
	for _, v := range check(sources) {
		t.Error(v)
	}
}

// TestCheckDetectsViolations proves that the check can fail.
func TestCheckDetectsViolations(t *testing.T) {
	found := check(load(t, filepath.Join("testdata", "forbidden"), "internal"))
	for _, want := range []string{
		"internal/manage/bad.go: may not import internal/connectors",
		"internal/manage/bad.go: SQL outside storage",
		"internal/manage/bad.go: only storage may use the database driver",
		"internal/manage/bad.go: may not open outbound connections",
		"internal/manage reaches internal/connectors",
		"internal/manage reaches internal/enforce",
		"internal/policy/bad.go: pure package may not import net/http",
		"internal/rogue/bad.go: package is not in the import matrix",
	} {
		if !slices.Contains(found, want) {
			t.Errorf("not detected: %s\nfound %q", want, found)
		}
	}
}
