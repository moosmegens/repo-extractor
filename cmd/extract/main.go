package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Repo is one [section] of the config file.
type Repo struct {
	Name    string   // section name = name of the new GitHub repo
	Src     string   // URL, local path, or owner/repo
	Root    string   // folder to promote to the new repo's root
	Paths   []string // files/folders to keep in place
	DestURL string   // optional: push here instead of creating a repo
	Public  bool     // default false = private
	Line    int
}

func main() {
	keep := flag.Bool("keep", false, "keep the temp working directories")
	only := flag.String("only", "", "only process the [section] with this name")
	jobs := flag.Int("j", 4, "how many repos to process in parallel")
	flag.Parse()

	file := "repos.conf"
	if flag.NArg() > 0 {
		file = flag.Arg(0)
	}

	repos, err := parseConfig(file)
	if err != nil {
		fatal(err)
	}
	if *only != "" {
		var f []Repo
		for _, r := range repos {
			if r.Name == *only {
				f = append(f, r)
			}
		}
		if len(f) == 0 {
			fatal(fmt.Errorf("no [%s] section in %s", *only, file))
		}
		repos = f
	}
	if len(repos) == 0 {
		fatal(fmt.Errorf("%s has no [sections]", file))
	}

	needGH, needFilter := false, false
	for _, r := range repos {
		if err := r.validate(); err != nil {
			fatal(fmt.Errorf("%s line %d [%s]: %w", file, r.Line, r.Name, err))
		}
		if r.DestURL == "" {
			needGH = true
		}
		if r.filters() {
			needFilter = true
		}
	}
	if err := checkTools(needGH, needFilter); err != nil {
		fatal(err)
	}

	workers := *jobs
	if workers < 1 {
		workers = 1
	}
	if workers > len(repos) {
		workers = len(repos)
	}
	fmt.Printf("processing %d repo(s), %d at a time\n", len(repos), workers)

	start := time.Now()
	var outMu sync.Mutex
	results := make([]error, len(repos))
	times := make([]time.Duration, len(repos))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	for i, r := range repos {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, r Repo) {
			defer wg.Done()
			defer func() { <-sem }()

			pw := &prefixWriter{mu: &outMu, dst: os.Stdout, prefix: "[" + r.Name + "] "}
			j := &job{w: pw, noPrompt: workers > 1}
			t := time.Now()
			err := process(j, r, *keep)
			if err != nil {
				j.printf("FAILED: %v\n", err)
			}
			pw.Flush()
			results[i], times[i] = err, time.Since(t).Round(time.Second)
		}(i, r)
	}
	wg.Wait()

	// ---- summary ----
	fmt.Printf("\n=== summary (%s total) ===\n", time.Since(start).Round(time.Second))
	failed := 0
	for i, r := range repos {
		if results[i] != nil {
			failed++
			fmt.Printf("  FAIL  %s  (%v)\n", r.Name, results[i])
		} else {
			fmt.Printf("  ok    %s  (%s)\n", r.Name, times[i])
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func parseConfig(file string) ([]Repo, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var repos []Repo
	var cur *Repo
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			repos = append(repos, Repo{Name: strings.TrimSpace(line[1 : len(line)-1]), Line: n})
			cur = &repos[len(repos)-1]
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("line %d: setting outside of a [section]", n)
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected key = value", n)
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch k {
		case "src":
			cur.Src = v
		case "root":
			cur.Root = v
		case "path":
			cur.Paths = append(cur.Paths, v)
		case "dest-url":
			cur.DestURL = v
		case "public":
			switch strings.ToLower(v) {
			case "true", "yes", "1":
				cur.Public = true
			case "false", "no", "0":
				cur.Public = false
			default:
				return nil, fmt.Errorf("line %d: public must be true/false", n)
			}
		default:
			return nil, fmt.Errorf("line %d: unknown key %q (use src, root, path, dest-url, public)", n, k)
		}
	}
	return repos, sc.Err()
}

func (r Repo) filters() bool { return r.Root != "" || len(r.Paths) > 0 }

func (r Repo) validate() error {
	if r.Src == "" {
		return fmt.Errorf("missing src")
	}
	if r.Root != "" && len(r.Paths) > 0 {
		return fmt.Errorf("use either root OR path lines, not both")
	}
	if r.Name == "" && r.DestURL == "" {
		return fmt.Errorf("empty section name")
	}
	return nil
}

func process(j *job, r Repo, keep bool) error {
	tmp, err := os.MkdirTemp("", "repo-extract-*")
	if err != nil {
		return err
	}
	if keep {
		j.println("working dir:", tmp)
	} else {
		defer os.RemoveAll(tmp)
	}
	repo := filepath.Join(tmp, "repo.git")

	if err := j.sh("", "git", "clone", "--bare", expandSource(r.Src), repo); err != nil {
		return fmt.Errorf("clone failed: %w", err)
	}

	if r.filters() {
		args := []string{"git", "filter-repo", "--force"}
		if r.Root != "" {
			args = append(args, "--subdirectory-filter", strings.Trim(r.Root, "/"))
		} else {
			for _, p := range r.Paths {
				args = append(args, "--path", strings.Trim(p, "/"))
			}
		}
		if err := j.sh(repo, args...); err != nil {
			return fmt.Errorf("filter-repo failed: %w", err)
		}
	} else {
		j.println("no root/path given -> copying the whole repo")
	}

	count, err := j.out(repo, "git", "rev-list", "--all", "--count")
	if err != nil || strings.TrimSpace(count) == "0" {
		return fmt.Errorf("no commits left; check path spelling (case-sensitive, relative to repo root)")
	}
	j.printf("kept %s commits\n", strings.TrimSpace(count))

	dest := r.DestURL
	if dest == "" {
		vis := "--private"
		if r.Public {
			vis = "--public"
		}
		u, err := j.out("", "gh", "repo", "create", r.Name, vis)
		if err != nil {
			return fmt.Errorf("gh repo create failed: %w", err)
		}
		dest = strings.TrimSpace(u)
		j.println("created:", dest)
	}

	if err := j.sh(repo, "git", "push", dest, "--all"); err != nil {
		return fmt.Errorf("push failed: %w (if HTTPS auth fails, run: gh auth setup-git)", err)
	}
	if err := j.sh(repo, "git", "push", dest, "--tags"); err != nil {
		return fmt.Errorf("push tags failed: %w", err)
	}
	j.println("done ->", dest)
	return nil
}

// ---------- per-repo command runner + output ----------

// job holds the (prefixed) output stream for one repo.
type job struct {
	w        io.Writer
	noPrompt bool // true when running in parallel: never wait on a terminal prompt
}

func (j *job) println(a ...any)          { fmt.Fprintln(j.w, a...) }
func (j *job) printf(f string, a ...any) { fmt.Fprintf(j.w, f, a...) }

func (j *job) cmd(dir string, args []string) *exec.Cmd {
	j.println("$", strings.Join(args, " "))
	c := exec.Command(args[0], args[1:]...)
	c.Dir = dir
	if j.noPrompt {
		// fail fast instead of several repos fighting over one password prompt
		c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	}
	return c
}

// sh runs a command, streaming its output (prefixed) to the terminal.
func (j *job) sh(dir string, args ...string) error {
	c := j.cmd(dir, args)
	c.Stdout, c.Stderr = j.w, j.w
	return c.Run()
}

// out runs a command and returns stdout (stderr still shown, prefixed).
func (j *job) out(dir string, args ...string) (string, error) {
	var buf bytes.Buffer
	c := j.cmd(dir, args)
	c.Stdout, c.Stderr = &buf, j.w
	err := c.Run()
	return buf.String(), err
}

// prefixWriter puts "[name] " in front of every line, and writes whole lines
// under a shared lock so parallel repos don't garble each other's output.
type prefixWriter struct {
	mu     *sync.Mutex
	dst    io.Writer
	prefix string
	buf    []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(p.buf[:i]), "\r")
		fmt.Fprintf(p.dst, "%s%s\n", p.prefix, line)
		p.buf = p.buf[i+1:]
	}
	return len(b), nil
}

// Flush writes any trailing text that didn't end in a newline.
func (p *prefixWriter) Flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buf) > 0 {
		fmt.Fprintf(p.dst, "%s%s\n", p.prefix, strings.TrimRight(string(p.buf), "\r"))
		p.buf = nil
	}
}

// ---------- helpers ----------

func checkTools(needGH, needFilter bool) error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git not found in PATH")
	}
	if needFilter {
		if err := exec.Command("git", "filter-repo", "--version").Run(); err != nil {
			return fmt.Errorf("git-filter-repo not found; install with: pip install git-filter-repo")
		}
	}
	if needGH {
		if _, err := exec.LookPath("gh"); err != nil {
			return fmt.Errorf("gh (GitHub CLI) not found; install it or give every repo a dest-url")
		}
	}
	return nil
}

// "owner/repo" -> https://github.com/owner/repo.git (unless it exists locally)
func expandSource(s string) string {
	if _, err := os.Stat(s); err == nil {
		return s
	}
	if !strings.Contains(s, ":") && !strings.HasPrefix(s, ".") && strings.Count(s, "/") == 1 {
		return "https://github.com/" + s + ".git"
	}
	return s
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
