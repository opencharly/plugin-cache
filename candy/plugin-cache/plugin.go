// Package cache is the importable form of the charly COMMAND-class plugin for the
// git-ref cache operator surface, usable in BOTH placements (F8): COMPILED INTO
// charly in-process (charly imports this package + registers NewProvider()/NewMeta()
// via plugins_generated.go; `charly cache <args>` dispatches IN-PROC via
// Invoke(OpRun) — dispatchInProcCommand) OR served OUT-OF-PROCESS (the cmd/serve
// shim; charly fork/execs the binary in CLI mode → CliMain). Both placements run the
// SAME runCacheCLI effect, so the command behaves identically regardless of placement.
//
// The command operates on the git-ref cache DIRECTLY through spec/refs (the
// established plugin pattern — plugin-box/plugin-docs/plugin-doctor/plugin-loader/
// plugin-marketplace all import spec/refs): the cache lives in the per-host
// charly.yml `cache:` section, shared on-disk state, so a plugin process reads and
// writes the SAME cache the core singleton uses. The bypass (SetBypass) is
// PERSISTED in the cache: git: section, so a fresh core process honors it at
// construction — the plugin owns the whole operator surface, core keeps only the
// mechanism (spec/refs) + the singleton.
package cache

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/cache"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/refs"
)

//go:embed schema/*.cue
var schemaFS embed.FS

// NewProvider returns the command provider for in-proc registration (compiled-in) or out-of-proc serving.
func NewProvider() pb.ProviderServer { return &provider{} }

// NewMeta advertises command:cache via sdk.NewMeta → BuildCapabilities so the
// COMPILED-IN path registers it as a command provider (buildUnitInProc → inprocProvider
// Class=command; the host builds its dynamic Kong grammar + dispatches Invoke(OpRun)) —
// together with this plugin's OWN self-contained CUE schema (schema/cache.cue) served over
// Describe. There is NO schema-less plugin: the served schema documents the command contract
// even though a command's args are pass-through CLI tokens, not a structured plugin_input (so
// the capability has no InputDef).
func NewMeta() pb.PluginMetaServer {
	return sdk.NewMeta(
		[]sdk.ProvidedCapability{{Class: "command", Word: "cache"}},
		schemaFS)
}

// CliMain is the OUT-OF-PROCESS CLI-mode entry (charly fork/execs the binary with the
// pass-through tokens after `charly cache`). It runs the SAME effect as the in-proc
// Invoke(OpRun) path, minus the reverse channel (so the OCI push/pull leaves report
// that they need the compiled-in placement).
func CliMain(args []string) int {
	if err := runCacheCLI(context.Background(), nil, args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

type provider struct{ pb.UnimplementedProviderServer }

// Invoke handles OpRun for the COMPILED-IN (in-proc) dispatch: decode the pass-through
// {args} and run the command effect in charly's own process. (Out-of-process dispatch
// is fork/exec → CliMain, never this gRPC path.) The reverse-channel executor is
// recovered from ctx so the OCI surface (push/pull) can reach verb:oci — the transport
// lives in candy/plugin-oci, never in core nor here.
func (provider) Invoke(ctx context.Context, req *pb.InvokeRequest) (*pb.InvokeReply, error) {
	if req.GetOp() != sdk.OpRun {
		return nil, fmt.Errorf("cache: unsupported op %q (only %q)", req.GetOp(), sdk.OpRun)
	}
	var in struct {
		Args []string `json:"args"`
	}
	if len(req.GetParamsJson()) > 0 {
		if err := json.Unmarshal(req.GetParamsJson(), &in); err != nil {
			return nil, fmt.Errorf("cache: decode args: %w", err)
		}
	}
	exec, err := sdk.ExecutorForInvoke(ctx, req.GetExecutorBrokerId())
	if err != nil {
		// The git-ref leaves need no executor; the OCI leaves do. Degrade to nil so
		// the git-ref surface still works if the reverse channel is absent, and let
		// the OCI leaves report the missing channel.
		exec = nil
	}
	if err := runCacheCLI(ctx, exec, in.Args); err != nil {
		return nil, err
	}
	return &pb.InvokeReply{}, nil
}

// CacheCmd is the `charly cache` CLI tree — the git-ref cache operator surface
// plus the OCI-transport surface for a named ArtifactStore cache. The unexported
// ctx/exec are the host reverse channel the OCI leaves use (kong ignores them).
type CacheCmd struct {
	ctx  context.Context
	exec *sdk.Executor

	Status  CacheStatusCmd  `cmd:"" help:"Show the git-ref cache and every named store (entries, size)"`
	Clear   CacheClearCmd   `cmd:"" help:"Drop every cached git answer, or one named store with --store"`
	Refresh CacheRefreshCmd `cmd:"" help:"Drop the cache and note the next resolution re-warms the refs"`
	Bypass  CacheBypassCmd  `cmd:"" help:"Persist the bypass — every resolution is fresh until turned off"`
	Push    CachePushCmd    `cmd:"" help:"Push a named cache (an OCI layout) to a registry"`
	Pull    CachePullCmd    `cmd:"" help:"Pull a named cache from a registry into its local OCI layout"`
	Ingest  CacheIngestCmd  `cmd:"" help:"Ingest a remote image ref into a named store (the registry store by default)"`
}

// CacheStatusCmd reports the git-ref cache file and every named store.
type CacheStatusCmd struct{}

func (c CacheStatusCmd) Run() error {
	g := refs.NewGitClient("")
	path, entries := g.CacheStatus()
	fmt.Printf("cache: %s\nentries: %d (latest tags + default branches + resolved SHAs + downloads)\n", path, entries)
	names, err := cache.NamedStores()
	if err != nil {
		return fmt.Errorf("list cache stores: %w", err)
	}
	for _, name := range names {
		dir, err := cache.StoreDir(name)
		if err != nil {
			return err
		}
		store := cache.OpenLayout(dir)
		size, err := treeSize(store.Dir())
		if err != nil {
			return fmt.Errorf("size of cache store %q: %w", name, err)
		}
		fmt.Printf("store %s: %d entries, %d bytes (%s)\n", name, store.Len(), size, store.Dir())
	}
	return nil
}

// treeSize sums the file sizes under dir.
func treeSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// clearRepoCache removes the ON-DISK remote-repo cache (~/.cache/charly/repos + every
// <repo>.view.<schema-identity>), not merely the ref answer index. Without this, `charly
// cache clear` left the fetched repo TREES in place, so a stale candy whose manifest uses
// a retired schema shape (e.g. the pre-SDD `version:` form) was still read by the next
// scan/validate and false-reddened it (opencharly/charly#804). A stale fetched candy must
// not survive a clear.
func clearRepoCache() error {
	dir, err := refs.RepoCacheDir()
	if err != nil {
		return err
	}
	return dropTree(dir)
}

// dropTree removes a cache directory other processes may be writing into.
func dropTree(dir string) error {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	// Drop it ATOMICALLY. A walk-and-delete sees a directory other charly processes on the
	// same host refill mid-walk, and its final rmdir then fails with ENOTEMPTY. Renaming
	// first takes the tree out of every writer's reach in one syscall: a concurrent writer
	// either lands in the renamed tree (and is deleted with it) or recreates the root,
	// which is the empty cache this command promises.
	stale, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+".stale-")
	if err != nil {
		return err
	}
	// MkdirTemp made the directory it returned; Remove it so the rename target is free.
	if err := os.Remove(stale); err != nil {
		return err
	}
	if err := os.Rename(dir, stale); err != nil {
		if os.IsNotExist(err) {
			// Another process dropped it first: the cache is already empty.
			return nil
		}
		return err
	}
	return os.RemoveAll(stale)
}

// CacheClearCmd drops every cached git answer (in-memory + the persisted file) AND the
// on-disk fetched-repo cache, or with --store one named store.
type CacheClearCmd struct {
	Store string `name:"store" help:"Drop this one named store (see status) and nothing else"`
}

// clearStore drops the named store. Only a name status lists is accepted, so the
// flag can never reach a directory that is not a store.
func clearStore(name string) error {
	names, err := cache.NamedStores()
	if err != nil {
		return fmt.Errorf("list cache stores: %w", err)
	}
	if !slices.Contains(names, name) {
		return fmt.Errorf("no cache store %q (stores: %s)", name, strings.Join(names, ", "))
	}
	dir, err := cache.StoreDir(name)
	if err != nil {
		return err
	}
	if err := dropTree(dir); err != nil {
		return fmt.Errorf("clear cache store %q: %w", name, err)
	}
	fmt.Printf("cache store %s cleared\n", name)
	return nil
}

func (c CacheClearCmd) Run() error {
	if c.Store != "" {
		return clearStore(c.Store)
	}
	if err := refs.NewGitClient("").ClearCache(); err != nil {
		return fmt.Errorf("clear cache: %w", err)
	}
	if err := clearRepoCache(); err != nil {
		return fmt.Errorf("clear fetched-repo cache: %w", err)
	}
	fmt.Println("git-ref cache cleared — the next resolution is fresh")
	return nil
}

// CacheRefreshCmd drops the cache and notes the next resolution re-warms the refs.
type CacheRefreshCmd struct{}

func (c CacheRefreshCmd) Run() error {
	if err := refs.NewGitClient("").ClearCache(); err != nil {
		return fmt.Errorf("refresh cache: %w", err)
	}
	if err := clearRepoCache(); err != nil {
		return fmt.Errorf("refresh fetched-repo cache: %w", err)
	}
	fmt.Println("git-ref cache dropped — the next resolution re-warms the refs")
	return nil
}

// CacheBypassCmd persists the bypass flag (SetBypass) — every resolution is fresh
// until turned off. The flag lives in the cache: git: section, so a fresh core
// process honors it at construction.
type CacheBypassCmd struct {
	Off bool `name:"off" help:"Turn the bypass off — the cache resumes"`
}

func (c CacheBypassCmd) Run() error {
	if err := refs.NewGitClient("").SetBypass(!c.Off); err != nil {
		return fmt.Errorf("bypass: %w", err)
	}
	if c.Off {
		fmt.Println("git-ref cache bypass cleared — the cache resumes")
	} else {
		fmt.Println("git-ref cache bypassed — every resolution is fresh until `charly cache bypass --off`")
	}
	return nil
}

// runCacheCLI is the command's ONE effect, shared by both placements: kong-parse the
// pass-through args into the CacheCmd tree and run the selected leaf. exec is the
// reverse-channel executor (nil in the out-of-process CliMain path, where the OCI
// leaves report the missing channel).
func runCacheCLI(ctx context.Context, exec *sdk.Executor, args []string) error {
	cli := &CacheCmd{ctx: ctx, exec: exec}
	return sdk.RunInProcCLI("cache", cli, args)
}
