# plugin-cache

The command `charly cache` says what charly keeps on this machine, and how large it is.

```console
$ charly cache
/home/ann/.cache/charly/store: 40.8 MB in 4517 files, 0 B of it left over. Entries by media type:
    1544 application/vnd.opencharly.load.v1+json
       1 application/vnd.opencharly.plugin.binary.v1
      75 application/vnd.opencharly.repository.v1
      75 application/vnd.opencharly.rev.v1
```

charly keeps everything it has fetched or computed in one store, and the next command takes it from there (D-STORE-3 in
[`DESIGN.md`](https://github.com/opencharly/opencharly/blob/main/DESIGN.md)). An entry is one such thing, for example one
commit of a repository, the result of loading a project, or a plugin that was built here. The command counts the entries by
their media type, which says what an entry is.

An entry has one file or many, and equal content is in the store once, however many entries have it. So the number of files
says nothing about the number of entries. "Left over" is the content that no entry has any more, because its entry was
replaced or removed.

`charly cache --format json` writes the same as JSON, for a program to read. The definition `#CacheReport` in
[`schema/cache.cue`](schema/cache.cue) says what each field is.

The command only reads. What is in the store is not fetched again, so a branch of a repository stays at the commit it had.
To fetch it again, write `--refresh` before the command, for example `charly --refresh box validate`.

## Develop

```sh
go test ./params -update      # after a change in schema/: generates params/cue_types_gen.go
go vet ./... && golangci-lint run ./... && go test -race -count=1 ./...
```

`-count=1` makes Go run the tests every time. They start the plugin as a program of its own, and Go does not see that this
program has changed: without the option it shows the result of an earlier run.
