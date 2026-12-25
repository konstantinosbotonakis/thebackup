package panel

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"thebackup/internal/testkit"
)

func dictionary(t *testing.T, data []byte) map[string]string {
	t.Helper()
	var texts map[string]string
	testkit.Must(t, json.Unmarshal(data, &texts))
	return texts
}

func TestTexts(t *testing.T) {
	el, en := dictionary(t, Greek), dictionary(t, English)
	used := map[string]bool{}
	files, err := filepath.Glob("*.js")
	testkit.Must(t, err)
	call, dynamic := regexp.MustCompile(`\bt\(\s*"([^"]+)"`), regexp.MustCompile("\\bt\\(\\s*[^\"\\s)]")
	for _, name := range append(files, "index.html") {
		data, err := os.ReadFile(name)
		testkit.Must(t, err)
		if bytes.ContainsRune(data, '`') {
			t.Errorf("%s: the page cuts indentation, so no text may span lines", name)
		}
		if name != "text.js" && dynamic.Match(data) {
			t.Errorf("%s: %s needs a fixed key", name, dynamic.Find(data))
		}
		for _, m := range append(call.FindAllSubmatch(data, -1), regexp.MustCompile(`data-(?:text|label)="([^"]+)"`).FindAllSubmatch(data, -1)...) {
			used[string(m[1])] = true
		}
	}
	for _, key := range []string{"mail_failure", "mail_monitor", "mail_deleted", "mail_deleted_ask", "mail_vault_failed", "mail_vault_works", "mail_damaged"} {
		used[key+"_subject"], used[key+"_body"] = true, true
	}
	places := regexp.MustCompile(`\{\w+\}`)
	names := func(s string) []string {
		return slices.Compact(slices.Sorted(slices.Values(places.FindAllString(s, -1))))
	}
	for key := range used {
		if el[key] == "" || en[key] == "" {
			t.Errorf("%s: missing text", key)
		}
		if !slices.Equal(names(el[key]), names(en[key])) {
			t.Errorf("%s: values differ between the languages", key)
		}
	}
	for _, texts := range []map[string]string{el, en} {
		for key := range maps.Keys(texts) {
			if !used[key] {
				t.Errorf("%s: unused text", key)
			}
		}
	}
}

// Messages that can reach the panel are package errors, job problems, row
// issues and direct HTTP errors. Each one needs a translation.
func TestServiceTexts(t *testing.T) {
	texts := dictionary(t, greekService)
	var files []string
	for _, place := range []string{"../*.go", "*.go", "../internal/*/*.go"} {
		found, err := filepath.Glob(place)
		testkit.Must(t, err)
		files = append(files, found...)
	}
	checked := 0
	// These only appear on the command line or in the service log.
	private := []string{"two accounts use the same key", "Review each condition. To accept all, append --accept-conditions followed by the Approval value.",
		"recovery requires an empty configuration directory and no existing state for the imported accounts",
		"is unavailable", "rejected the operation", "gave an empty or invalid result", "something at this address keeps a new repository from being made"}
	check := func(at gotoken.Position, e ast.Expr) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.STRING {
			return
		}
		checked++
		s, err := strconv.Unquote(lit.Value)
		testkit.Must(t, err)
		if s != "" && texts[s] == "" && !slices.Contains(private, s) {
			t.Errorf("%s: no translation for %q", at, s)
		}
	}
	fset := gotoken.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(fset, name, nil, 0)
		testkit.Must(t, err)
		for _, decl := range tree.Decls {
			if g, ok := decl.(*ast.GenDecl); ok && g.Tok == gotoken.VAR {
				ast.Inspect(g, func(n ast.Node) bool {
					if c, ok := n.(*ast.CallExpr); ok {
						if f, ok := c.Fun.(*ast.SelectorExpr); ok && f.Sel.Name == "New" && len(c.Args) <= 2 {
							check(fset.Position(c.Pos()), c.Args[len(c.Args)-1])
						}
						if f, ok := c.Fun.(*ast.Ident); ok && f.Name == "New" && tree.Name.Name == "refuse" {
							check(fset.Position(c.Pos()), c.Args[1])
						}
					}
					return true
				})
			}
			if f, ok := decl.(*ast.FuncDecl); ok && f.Name.Name == "problem" {
				ast.Inspect(f, func(n ast.Node) bool {
					if r, ok := n.(*ast.ReturnStmt); ok {
						check(fset.Position(r.Pos()), r.Results[0])
					}
					return true
				})
			}
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for i, left := range n.Lhs {
					if f, ok := left.(*ast.SelectorExpr); ok && i < len(n.Rhs) && slices.Contains([]string{"Problem", "Issue", "Reason"}, f.Sel.Name) {
						check(fset.Position(n.Pos()), n.Rhs[i])
					}
				}
			case *ast.CallExpr:
				if f, ok := n.Fun.(*ast.SelectorExpr); ok && f.Sel.Name == "Error" && len(n.Args) == 3 {
					check(fset.Position(n.Pos()), n.Args[1])
				}
			}
			return true
		})
	}
	if checked < 250 {
		t.Fatalf("the search only finds %d messages", checked)
	}
}

// A translated word is never the name of a field. The service refuses it, but
// only in the other language.
func TestFieldNames(t *testing.T) {
	files, err := filepath.Glob("*.js")
	testkit.Must(t, err)
	blocks := 0
	list := regexp.MustCompile(`(?s)for \(const \[(?:key|value|action)\b[^\]]*\] of \[(.*?)\]\) \{`)
	first := regexp.MustCompile(`(?m)^\s*\[\s*t\(.*$`)
	for _, file := range files {
		data, err := os.ReadFile(file)
		testkit.Must(t, err)
		for _, block := range list.FindAllSubmatch(data, -1) {
			blocks++
			if bad := first.Find(block[1]); bad != nil {
				t.Errorf("%s: translated field name: %s", file, bad)
			}
		}
	}
	if blocks < 3 {
		t.Fatalf("the search only finds %d lists", blocks)
	}
}

// Open the page in both languages and use it like a person would.
func TestPage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is not installed")
	}
	pages, err := json.Marshal(map[string]string{"en": Page("n", "en"), "el": Page("n", "el")})
	testkit.Must(t, err)
	file := filepath.Join(t.TempDir(), "pages.json")
	testkit.Must(t, os.WriteFile(file, pages, 0600))
	run := exec.Command(node, "--test", "--test-reporter=spec", "page_test.mjs")
	run.Env = append(os.Environ(), "PAGES="+file)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
