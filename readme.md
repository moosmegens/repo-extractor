# school-repo-extractor

ai notice: 100% made with claude

Two small Go command-line tools for copying GitHub repos into your own account:

| Tool | What it does |
|---|---|
| `listorg` | Lists every repo of a GitHub org/user and writes them into a `.conf` file |
| `extract` | Reads a `.conf` file and, for each repo, creates a **new** repo on your account and pushes it. Copies the whole repo, or only the history of chosen files/folders. Runs repos in parallel |

The original repos are never modified. All work happens in temporary clones that are deleted afterwards.

## Requirements

- [Go](https://go.dev/dl/) 1.18 or newer (only to build)
- `git`
- [GitHub CLI](https://cli.github.com/) (`gh`), logged in: `gh auth login`
- [`git-filter-repo`](https://github.com/newren/git-filter-repo), **only** if a section uses `root` or `path`: `pip install git-filter-repo`

One-time, so git can push over HTTPS without password prompts:

```
gh auth setup-git
```

## Project layout

```
school-repo-extractor/
├── go.mod
├── README.md
├── repos.conf          <- your config (example)
└── cmd/
    ├── extract/main.go
    └── listorg/main.go
```

If `go.mod` says `go 1.16`, fix it: `go mod edit -go=1.18`.

## Build executables

From the project root:

```powershell
# Windows
go build -o bin/extract.exe ./cmd/extract
go build -o bin/listorg.exe ./cmd/listorg
```

```bash
# Linux / macOS
go build -o bin/extract ./cmd/extract
go build -o bin/listorg ./cmd/listorg
```

Cross-compile for another OS by setting `GOOS` / `GOARCH`, e.g. `GOOS=linux GOARCH=amd64 go build -o bin/extract ./cmd/extract`.

To use them from anywhere, put the `bin` folder on your `PATH`. The executables need no other files, but `git`, `gh` (and `git-filter-repo` when filtering) must be installed on the machine that runs them.

You can also run without building: `go run ./cmd/extract repos.conf`.

## Typical workflow

```bash
# 1. list all repos of an org into a config file
listorg Sint-Lucas                     # writes Sint-Lucas.conf

# 2. open Sint-Lucas.conf and delete/comment out (#) the repos you don't want

# 3. copy them all to your account
extract Sint-Lucas.conf
```

Every section creates one repo, so review the file before step 3.

## `extract`

```
extract [flags] [config-file]
```

The config file defaults to `repos.conf` **in the current directory**. Flags must come **before** the file name.

| Flag | Default | Meaning |
|---|---|---|
| `-j N` | `4` | How many repos to process in parallel (`-j 1` = one by one) |
| `-only NAME` | | Only process the `[NAME]` section |
| `-keep` | off | Keep the temp clones (prints their location) for debugging |

Output lines are prefixed with the repo name, and a summary with `ok` / `FAIL` and timings is printed at the end. The exit code is 1 if any repo failed. A failing repo never stops the others.

### Config file format

```ini
# comments start with # or ;

# Whole repo, full history
[my-whole-repo]
src = https://github.com/some-org/some-repo

# Only one folder, promoted to the new repo's root
[my-project]
src  = some-org/assignments
root = week3/project

# Only some files/folders, kept at their original location
[my-labs]
src    = some-org/course
path   = labs/lab1
path   = README.md
public = true

# Push to a repo you already created (empty) instead of creating one
[side-thing]
src      = some-org/group-work
root     = src/my-part
dest-url = git@github.com:YOUR-USERNAME/side-thing.git
```

| Key | Meaning |
|---|---|
| `[section name]` | Name of the **new** repo on your account. Use `[some-org/name]` to create it under an org. With `dest-url`, it is only a label (and what `-only` matches) |
| `src` | Where to copy from: `owner/repo`, a full URL, or a local path |
| `root` | Folder to turn into the new repo's root (history of that folder only) |
| `path` | File/folder to keep in place. Repeat the line for several |
| `dest-url` | Optional. Push to this existing empty repo instead of creating one |
| `public` | Optional. `true`/`false`, default `false` (private) |

Use `root` **or** `path` lines, not both. With neither, the whole repo is copied and `git-filter-repo` isn't needed. Paths are case-sensitive and relative to the source repo root.

### What happens to existing repos

- **No `dest-url`:** the repo is cloned first, then `gh repo create` fails if the name is already taken. That section is marked `FAIL`, nothing is overwritten, and the others continue.
- **With `dest-url`:** it pushes straight to that repo. An empty repo, or one that already has this exact history, works. If the repo has different commits, git rejects the push. Nothing is force-pushed.
- When re-running after a partial failure, use `-only NAME` or delete the finished sections from the file.

## `listorg`

```
listorg [flags] <org-or-user>
```

Flags must come **before** the org name.

| Flag | Default | Meaning |
|---|---|---|
| `-out FILE` | `<org>.conf` | Output file |
| `-no-archived` | off | Skip archived repos |
| `-no-forks` | off | Skip forks |
| `-public` | off | Add `public = true` to every section |
| `-limit N` | `1000` | Max repos to fetch |
| `-force` | off | Overwrite the output file if it exists |

It refuses to overwrite an existing file without `-force`. Private repos are only listed if your `gh` account has access to them. Each generated section is the repo's own name with no `root`/`path`, so it copies the whole repo.

## Good to know

- **Authors stay:** commit authors, emails and messages are copied as they are, so school usernames remain in the history.
- **Renames:** with `root`/`path`, history from before a file was moved into the chosen folder is dropped. Add the file's old path as another `path` line to keep it.
- **Large files:** GitHub warns above 50 MB and rejects files above 100 MB. A warning during push is harmless.
- **Parallel runs:** with `-j` above 1, git never waits on a password prompt (it fails instead). Run `gh auth setup-git` first, or use `-j 1`.
- **Rate limits:** very high `-j` values can make GitHub throttle repo creation. `4` is a safe default.
- **Check the rules:** if the repos contain coursework, make sure your school allows copying them.

## Troubleshooting

| Error | Fix |
|---|---|
| `predeclared any requires go1.18 or later` | `go mod edit -go=1.18` |
| `directory not found` when running | Run from the project root and use the folder path, e.g. `./cmd/extract` |
| `go.mod file not found` | `go mod init school-repo-extractor` in the project root |
| `git-filter-repo not found` | `pip install git-filter-repo` (only needed for `root`/`path`) |
| `gh repo create failed` | Name already exists on your account, or `gh auth login` is missing |
| `push failed` with auth errors | `gh auth setup-git`, or run with `-j 1` |
| `no commits left` | The `root`/`path` doesn't exist in the repo. Check spelling and case |