package cache

import (
	"os"
	"path/filepath"
	"testing"
)

// TestClearRepoCacheRemovesFetchedTrees is the regression guard for opencharly/charly#804:
// `charly cache clear` dropped only the ref answer index, leaving the fetched repo TREES
// on disk, so a stale candy whose manifest used a retired schema shape was still read by
// the next scan/validate and false-reddened it. clearRepoCache must remove the whole repos
// cache directory (pristine trees AND the schema-keyed .view.* derived views).
func TestClearRepoCacheRemovesFetchedTrees(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_REPO_CACHE", root)

	// A pristine fetched repo + a schema-keyed derived view, the two shapes that survive.
	for _, d := range []string{
		filepath.Join(root, "github.com/opencharly/plugin-ollama@v2026.239.1609"),
		filepath.Join(root, "github.com/opencharly/plugin-ollama@v2026.239.1609.view.abc123"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("seed %s: %v", d, err)
		}
		if err := os.WriteFile(filepath.Join(d, "charly.yml"), []byte("x: {}\n"), 0o644); err != nil {
			t.Fatalf("seed file: %v", err)
		}
	}

	if err := clearRepoCache(); err != nil {
		t.Fatalf("clearRepoCache: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("clearRepoCache must remove the repos cache dir %s (stat err = %v)", root, err)
	}
}

// TestClearRepoCacheNoDirIsNoOp proves an absent cache dir is a clean no-op, not an error.
func TestClearRepoCacheNoDirIsNoOp(t *testing.T) {
	t.Setenv("CHARLY_REPO_CACHE", filepath.Join(t.TempDir(), "does-not-exist"))
	if err := clearRepoCache(); err != nil {
		t.Fatalf("clearRepoCache on an absent dir must be a no-op, got: %v", err)
	}
}

// TestClearRepoCacheToleratesAConcurrentWriter is the regression guard for
// opencharly/charly#1460: a charly process on the same host writing into the repos cache
// while the clear walks it made os.RemoveAll fail with ENOTEMPTY, so a correct clear was
// reported as an error. The clear renames the tree aside first, so a writer that lands
// during the clear either follows it into the stale tree or recreates the root.
func TestClearRepoCacheToleratesAConcurrentWriter(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_REPO_CACHE", root)
	seed := filepath.Join(root, "github.com/opencharly/layer-supervisord@v2026.314.0710")
	if err := os.MkdirAll(seed, 0o755); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// A writer racing the drop: it keeps creating entries under the root for as long as
	// the test runs, which is what made RemoveAll see a directory refill mid-walk.
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.MkdirAll(filepath.Join(root, "github.com", "opencharly", "race"), 0o755)
			_ = os.WriteFile(filepath.Join(root, "github.com", "opencharly", "race", "f"), []byte("x"), 0o644)
		}
	}()

	if err := clearRepoCache(); err != nil {
		close(stop)
		<-done
		t.Fatalf("clearRepoCache must not fail because another process is writing: %v", err)
	}
	close(stop)
	<-done
}
