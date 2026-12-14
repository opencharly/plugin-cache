package cache

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/opencharly/spec/cache"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := runCacheCLI(context.Background(), nil, args)
	os.Stdout = old
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), runErr
}

func seed(t *testing.T, name string) *cache.Layout {
	t.Helper()
	dir, err := cache.StoreDir(name)
	if err != nil {
		t.Fatal(err)
	}
	l := cache.OpenLayout(dir)
	if err := l.Put("k", cache.Entry{Payload: []byte(`"v"`)}); err != nil {
		t.Fatal(err)
	}
	return l
}

// Every named store is visible, and one of them can be dropped without the others.
func TestStatusListsStoresAndClearDropsOne(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	drop, keep := seed(t, "gh-http"), seed(t, "content")

	out, err := run(t, "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"store content: 1 entries, ", "store gh-http: 1 entries, "} {
		if !strings.Contains(out, want) {
			t.Fatalf("status lacks %q:\n%s", want, out)
		}
	}

	if _, err := run(t, "clear", "--store", "gh-http"); err != nil {
		t.Fatal(err)
	}
	if drop.Len() != 0 || keep.Len() != 1 {
		t.Fatalf("after clear --store gh-http: gh-http=%d content=%d, want 0 and 1", drop.Len(), keep.Len())
	}
}

// A name that is not a store is the caller's error, never a silent success.
func TestClearUnknownStore(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
	for _, name := range []string{"nope", "../x"} {
		if _, err := run(t, "clear", "--store", name); err == nil {
			t.Fatalf("clear --store %s: want an error", name)
		}
	}
}
