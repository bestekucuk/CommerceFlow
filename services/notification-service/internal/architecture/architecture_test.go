// Package architecture checks the layering of this service (docs/architecture/overview.md).
package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	repo   = "github.com/commerceflow/commerceflow/"
	module = repo + "services/notification-service"
)

// violation returns why a file in pkg (relative to the module) may not import path, or "".
func violation(pkg, path string, isTest bool) string {
	in := func(p, layer string) bool { return p == layer || strings.HasPrefix(p, layer+"/") }
	if strings.HasPrefix(path, repo) && !in(path, module) {
		return "imports another component"
	}
	if isTest {
		return ""
	}
	own := strings.TrimPrefix(path, module+"/")
	isOwn := own != path
	thirdParty := !isOwn && strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
	if in(pkg, "internal/domain") {
		if isOwn && !in(own, "internal/domain") {
			return "domain depends on an outer layer"
		}
		if thirdParty || in(path, "database/sql") || in(path, "net/http") {
			return "domain depends on a framework or driver"
		}
	}
	if in(pkg, "internal/application") && isOwn && !in(own, "internal/application") && !in(own, "internal/domain") {
		return "application depends on an adapter"
	}
	return ""
}

func TestImportsFollowTheLayers(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	err = filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(file) != ".go" {
			return err
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		files++
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if why := violation(filepath.ToSlash(filepath.Dir(rel)), path, strings.HasSuffix(rel, "_test.go")); why != "" {
				t.Errorf("%s: %s: %s", rel, why, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 5 {
		t.Fatalf("only %d Go files found: the test looks in the wrong folder", files)
	}
}

func TestViolationsAreDetected(t *testing.T) {
	tests := map[string]struct {
		pkg, path string
		isTest    bool
		forbidden bool
	}{
		"domain -> stdlib":              {"internal/domain", "time", false, false},
		"domain -> driver":              {"internal/domain", "github.com/jackc/pgx/v5", false, true},
		"domain -> net/http":            {"internal/domain", "net/http", false, true},
		"domain -> application":         {"internal/domain", module + "/internal/application", false, true},
		"application -> domain":         {"internal/application", module + "/internal/domain", false, false},
		"application -> infrastructure": {"internal/application", module + "/internal/infrastructure/postgres", false, true},
		"application -> transport":      {"internal/application", module + "/internal/transport/http", false, true},
		"infrastructure -> application": {"internal/infrastructure/kafka", module + "/internal/application", false, false},
		"any -> other service":          {"cmd/x", repo + "services/order-service/internal/domain", false, true},
		"test -> other service":         {"tests/integration", repo + "services/order-service/internal/domain", true, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if why := violation(tc.pkg, tc.path, tc.isTest); (why != "") != tc.forbidden {
				t.Fatalf("violation = %q, forbidden = %v", why, tc.forbidden)
			}
		})
	}
}
