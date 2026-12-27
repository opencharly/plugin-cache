package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/plugin-cache/params"
	"github.com/opencharly/sdk/plugintest"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
)

func TestTheRepositorySaysWhatThePluginDescribes(t *testing.T) {
	plugintest.Repository(t, plugintest.Start(t, "./cmd/serve", nil))
}

func TestTheCommandTakesNoArgument(t *testing.T) {
	plugintest.Schema(t, map[string]map[string]bool{
		"#CacheSubcommand.argument": {`{}`: true, `{status: true}`: false},
		"#CacheReport": {
			`{directory: "/s", entry: {"text/plain": 1}, content: {file: 2, byte: 0}, unneeded: {file: 0, byte: 0}}`: true,
			`{directory: "/s", entry: {}, content: {file: 0, byte: 0}, unneeded: {file: 0, byte: 0}}`:                true,
			`{directory: "/s", entry: {}, content: {file: 0, byte: -1}, unneeded: {file: 0, byte: 0}}`:               false,
			`{directory: "s", entry: {}, content: {file: 0, byte: 0}, unneeded: {file: 0, byte: 0}}`:                 false,
			`{directory: "/s", entry: {}, content: {file: 0, byte: 0}}`:                                              false,
		},
	})
}

func TestTheCommandSaysWhatTheStoreHolds(t *testing.T) {
	root := t.TempDir()
	store := storekit.OpenStoreDir(filepath.Join(root, "store"))
	blob := func(size int) string { return must(store.PutBlob([]byte(strings.Repeat("x", size))))(t) }
	for _, e := range []storekit.Entry{
		{Key: storekit.KeyOf("load", "a"), MediaType: "text/plain", Payload: blob(400)},
		{Key: storekit.KeyOf("load", "b"), MediaType: "text/plain", Payload: blob(400)}, // the same content, which is there once
		{Key: storekit.KeyOf("repository", "a"), MediaType: "application/x-tar", Payload: blob(900_000)},
	} {
		must(store.PutEntry(e))(t)
	}
	layer, config := blob(7), must(store.PutBlob([]byte(`{}`)))(t)
	image := must(store.PutBlob(fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",`+
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":2},`+
		`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":7}]}`, config, layer)))(t)
	must(store.PutEntry(storekit.Entry{Key: image, MediaType: "application/vnd.oci.image.manifest.v1+json", Payload: image}))(t)
	blob(12_345) // no entry has it

	files, size := onDisk(t, root)
	before := listing(t, root)
	plugin := plugintest.Start(t, "./cmd/serve", core{root: root})

	stdout, stderr, exit := call(t, plugin, "json")
	var seen params.CacheReport
	if err := json.Unmarshal([]byte(stdout), &seen); err != nil || exit != 0 || stderr != "" {
		t.Fatalf("%v, exit status %d, stderr %q, stdout %q", err, exit, stderr, stdout)
	}
	want := fmt.Sprintf(`{"directory":%q,"entry":{"application/vnd.oci.image.manifest.v1+json":1,"application/x-tar":1,"text/plain":2},"content":{"file":%d,"byte":%d},"unneeded":{"file":1,"byte":12345}}`+"\n",
		store.Dir(), files, size)
	if stdout != want {
		t.Errorf("json:\n%swant\n%s", stdout, want)
	}
	plugintest.Schema(t, map[string]map[string]bool{"#CacheReport": {stdout: true}})

	stdout, stderr, exit = call(t, plugin, "text")
	want = fmt.Sprintf("%s: %.1f kB in %d files, 12.3 kB of it left over. Entries by media type:\n"+
		"       1 application/vnd.oci.image.manifest.v1+json\n       1 application/x-tar\n       2 text/plain\n", store.Dir(), float64(size)/1000, files)
	if stdout != want || stderr != "" || exit != 0 {
		t.Errorf("text, exit status %d, stderr %q:\n%swant\n%s", exit, stderr, stdout, want)
	}
	if after := listing(t, root); after != before {
		t.Errorf("the command changed the store:\n%swas\n%s", after, before)
	}
}

func TestAMachineWithoutAStoreHasNothingInIt(t *testing.T) {
	root := t.TempDir()
	stdout, stderr, exit := call(t, plugintest.Start(t, "./cmd/serve", core{root: root}), "json")
	want := fmt.Sprintf(`{"directory":"%s/store","entry":{},"content":{"file":0,"byte":0},"unneeded":{"file":0,"byte":0}}`+"\n", root)
	if stdout != want || stderr != "" || exit != 0 {
		t.Errorf("exit status %d, stderr %q, stdout %q, want %q", exit, stderr, stdout, want)
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 0 {
		t.Errorf("the command left %v, %v", left, err)
	}
}

func TestTheCommandFailsWhereTheStoreCannotBeRead(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "store"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "store", "index.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		host core
		says string
	}{
		"an index that is broken":   {core{root: root}, "index"},
		"a host path without place": {core{}, "has no root on this host"},
	} {
		stdout, stderr, exit := call(t, plugintest.Start(t, "./cmd/serve", c.host), "text")
		if stdout != "" || !strings.Contains(stderr, c.says) || exit != 1 {
			t.Errorf("%s: exit status %d, stdout %q, stderr %q, want one with %q", name, exit, stdout, stderr, c.says)
		}
	}
}

func TestAnAmountHasTheUnitThatFits(t *testing.T) {
	for size, want := range map[params.CacheNumber]string{0: "0 B", 999: "999 B", 1000: "1.0 kB", 999_949: "999.9 kB", 999_950: "1.0 MB", 40_627_770: "40.6 MB", 5_000_000_000: "5.0 GB", 7_100_000_000_000_000: "7100.0 TB"} {
		if got := amount(size); got != want {
			t.Errorf("%d: %q, want %q", size, got, want)
		}
	}
}

// core answers where the cache root of this host is, as core does.
type core struct {
	pb.UnimplementedCharlyServer
	root string
}

func (c core) Get(_ context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	below, asked := strings.CutPrefix(string(in.GetGet()), `{"host_path":"$CHARLY_CACHE_HOME`)
	if !asked || c.root == "" {
		return nil, callerror.Errorf("unavailable", "%s has no root on this host", in.GetGet())
	}
	return &pb.GetOutput{Get: []byte(`{"host_path":"` + c.root + below)}, nil
}

// call runs the command as core does, and returns what it wrote and its exit status.
func call(t *testing.T, plugin pb.CharlyClient, format string) (stdout, stderr string, exit int) {
	t.Helper()
	stream, err := plugin.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("0", 32)
	if err := stream.Send(&pb.TerminalFrame{
		CallId:     id,
		HeaderJson: fmt.Appendf(nil, `{"call_id":%q,"key":"subcommand:cache","project":"sha256:%s","deadline":"60s"}`, id, strings.Repeat("a", 64)),
		InputJson:  fmt.Appendf(nil, `{"config":{},"directory":"/","format":%q}`, format),
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	exit = -1
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return stdout, stderr, exit
		}
		if err != nil {
			t.Fatal(err)
		}
		var arm struct {
			Chunk struct {
				Stream string `json:"stream"`
				Data   []byte `json:"data"`
			} `json:"chunk"`
			Exit *struct {
				Status int `json:"exit_status"`
			} `json:"exit"`
		}
		if err := json.Unmarshal(frame.GetStreamJson(), &arm); err != nil {
			t.Fatal(err)
		}
		switch arm.Chunk.Stream {
		case "stdout":
			stdout += string(arm.Chunk.Data)
		case "stderr":
			stderr += string(arm.Chunk.Data)
		}
		if arm.Exit != nil {
			exit = arm.Exit.Status
		}
	}
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// listing is each file below root with its size and the time it was last written.
func listing(t *testing.T, root string) string {
	t.Helper()
	var all strings.Builder
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		fmt.Fprintln(&all, path, info.Mode(), info.Size(), info.ModTime())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all.String()
}

func onDisk(t *testing.T, root string) (files, size int64) {
	t.Helper()
	err := filepath.WalkDir(filepath.Join(root, "store", "blobs"), func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files, size = files+1, size+info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, size
}
