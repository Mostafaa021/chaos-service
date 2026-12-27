package wiring_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The app shows words for every action that the server records.
func TestTheAppHasWordsForEveryAuditedAction(t *testing.T) {
	b, err := os.ReadFile("../../web/src/app/core/words.ts")
	if err != nil {
		t.Fatal(err)
	}
	_, words, _ := strings.Cut(string(b), "export const actions")
	words, _, _ = strings.Cut(words, "};")
	recorded := regexp.MustCompile(`(?:Audit\(.*?, |what :?= |AuditEntry\{.*?Action: )"([a-z]+(?:[.-][a-z-]+)*)"`)
	found := map[string]bool{}
	if err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		for _, m := range recorded.FindAllStringSubmatch(string(b), -1) {
			found[m[1]] = true
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(found) < 18 || !found["runs.prune"] {
		t.Fatalf("only %d actions found in the code: %v", len(found), found)
	}
	for a := range found {
		if !strings.Contains(words, "'"+a+"': ") && !strings.Contains(words, "\n  "+a+": ") {
			t.Errorf("%q has no words in web/src/app/core/words.ts", a)
		}
	}
}
