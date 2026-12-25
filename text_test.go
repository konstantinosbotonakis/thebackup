package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func dictionary(t *testing.T, data []byte) map[string]string {
	t.Helper()
	var texts map[string]string
	must(t, json.Unmarshal(data, &texts))
	return texts
}

func TestTexts(t *testing.T) {
	el, en := dictionary(t, greek), dictionary(t, english)
	used := map[string]bool{}
	files, err := filepath.Glob("panel/*.js")
	must(t, err)
	call, dynamic := regexp.MustCompile(`\bt\(\s*"([^"]+)"`), regexp.MustCompile("\\bt\\(\\s*[^\"\\s)]")
	for _, name := range append(files, "panel/index.html") {
		data, err := os.ReadFile(name)
		must(t, err)
		if name != "panel/text.js" && dynamic.Match(data) {
			t.Errorf("%s: %s needs a fixed key", name, dynamic.Find(data))
		}
		for _, m := range append(call.FindAllSubmatch(data, -1), regexp.MustCompile(`data-(?:text|label)="([^"]+)"`).FindAllSubmatch(data, -1)...) {
			used[string(m[1])] = true
		}
	}
	for _, key := range []string{"mail_failure", "mail_monitor", "mail_deleted", "mail_deleted_ask"} {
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
	files, err := filepath.Glob("*.go")
	must(t, err)
	// These only appear on the command line or in the service log.
	private := []string{"Review each condition. To accept all, append --accept-conditions followed by the Approval value.",
		"recovery requires an empty configuration directory and no existing state for the imported accounts"}
	check := func(at gotoken.Position, e ast.Expr) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.STRING {
			return
		}
		s, err := strconv.Unquote(lit.Value)
		must(t, err)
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
		must(t, err)
		for _, decl := range tree.Decls {
			if g, ok := decl.(*ast.GenDecl); ok && g.Tok == gotoken.VAR {
				ast.Inspect(g, func(n ast.Node) bool {
					if c, ok := n.(*ast.CallExpr); ok {
						if f, ok := c.Fun.(*ast.SelectorExpr); ok && f.Sel.Name == "New" && len(c.Args) == 1 {
							check(fset.Position(c.Pos()), c.Args[0])
						}
						if f, ok := c.Fun.(*ast.Ident); ok && f.Name == "refuse" {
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
}

// A translated word is never the name of a field. The service refuses it, but
// only in the other language.
func TestFieldNames(t *testing.T) {
	files, err := filepath.Glob("panel/*.js")
	must(t, err)
	list := regexp.MustCompile(`(?s)for \(const \[(?:key|value|action)\b[^\]]*\] of \[(.*?)\]\) \{`)
	first := regexp.MustCompile(`(?m)^\s*\[\s*t\(.*$`)
	for _, file := range files {
		data, err := os.ReadFile(file)
		must(t, err)
		for _, block := range list.FindAllSubmatch(data, -1) {
			if bad := first.Find(block[1]); bad != nil {
				t.Errorf("%s: translated field name: %s", file, bad)
			}
		}
	}
}

func TestNotice(t *testing.T) {
	mail := composeNotice("ops@example.test", "mail_failure", "{account}", "alice", "{time}", "2026-12-24T02:00:00Z", "{job}", "0123456789ab")
	head, body, _ := strings.Cut(mail, "\r\n\r\n")
	for _, line := range strings.Split(head, "\r\n") {
		if strings.ContainsFunc(line, func(r rune) bool { return r > 126 }) {
			t.Errorf("header is not plain ASCII: %q", line)
		}
	}
	if !strings.HasPrefix(body, "An operation for alice did not finish") || !strings.Contains(body, "Μια εργασία του λογαριασμού alice") || strings.Contains(mail, "{") {
		t.Errorf("unexpected notice: %q", mail)
	}
}
