// Package cache is the command `charly cache`: it says what the one store of charly holds (D-STORE-3). What the store
// is made of only storekit knows; this package counts.
//
// One server serves it in both places a plugin runs: core calls NewServer in its own process for the copy its binary
// carries, and cmd/serve starts the same server as a process of its own (D-CORE-4, D-PROTO-3).
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/opencharly/plugin-cache/params"
	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/storekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// place is where core has its store (D-STORE-1). Only core knows the root on this host (D-PROTO-24).
const place = "$CHARLY_CACHE_HOME/store"

type server struct{ *sdk.Meta }

// NewServer is the plugin's method-table server.
func NewServer() pb.CharlyServer {
	describe := spec.DescribeOutput{Module: "github.com/opencharly/plugin-cache"}
	describe.Method.Subcommand = map[string][]spec.Word{"cache": {"run"}}
	return server{sdk.NewMeta(describe)}
}

func (server) Run(stream pb.Charly_RunServer) error {
	return sdk.ServeCommandOf(stream, "cache", run)
}

func run(ctx context.Context, c sdk.Command, _ struct{}) error {
	core, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return err
	}
	at, err := core.Get(ctx, spec.StoreKeyWire{HostPath: place})
	if err != nil {
		return err
	}
	seen, err := look(storekit.OpenStoreDir(string(at.HostPath)))
	if err != nil {
		return err
	}
	if c.Format == "json" {
		return json.NewEncoder(c.Stdout).Encode(seen)
	}
	return write(c, seen)
}

// look counts what the store holds. Other programs may use it meanwhile, so a file can be gone before it is measured;
// that one is not counted.
func look(store *storekit.Store) (params.CacheReport, error) {
	seen := params.CacheReport{Directory: spec.Directory(store.Dir()), Entry: map[string]spec.Count{}}
	entries, err := store.Entries()
	if err != nil {
		return seen, err
	}
	for _, e := range entries {
		seen.Entry[e.MediaType]++
	}
	blobs, err := store.Blobs()
	if err != nil {
		return seen, err
	}
	for _, digest := range blobs {
		file, err := store.BlobPath(digest)
		if err != nil {
			return seen, err
		}
		info, err := os.Stat(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return seen, err
		}
		seen.Content.File++
		seen.Content.Byte += params.CacheNumber(info.Size())
	}
	unneeded, err := store.UnreferencedBlobs()
	if err != nil {
		return seen, err
	}
	seen.Unneeded = params.CacheAmount{File: params.CacheNumber(len(unneeded)), Byte: params.CacheNumber(storekit.BlobBytes(unneeded))}
	return seen, nil
}

func write(c sdk.Command, seen params.CacheReport) error {
	var text strings.Builder
	fmt.Fprintf(&text, "%s: %s in %d files, %s of it left over. Entries by media type:\n",
		seen.Directory, amount(seen.Content.Byte), seen.Content.File, amount(seen.Unneeded.Byte))
	for _, mediaType := range slices.Sorted(maps.Keys(seen.Entry)) {
		fmt.Fprintf(&text, "%8d %s\n", seen.Entry[mediaType], mediaType)
	}
	_, err := io.WriteString(c.Stdout, text.String())
	return err
}

// amount is a number of bytes in the unit that fits it.
func amount(bytes params.CacheNumber) string {
	if bytes < 1000 {
		return fmt.Sprintf("%d B", bytes)
	}
	size, unit := float64(bytes)/1000, "kB"
	for _, larger := range []string{"MB", "GB", "TB"} {
		if size < 999.95 { // from there on it would be shown as 1000.0
			break
		}
		size, unit = size/1000, larger
	}
	return fmt.Sprintf("%.1f %s", size, unit)
}
