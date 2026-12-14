package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/extremenelson/doneness/internal/leak"
)

// helperName is the remote helper git runs for a doneness:: URL. It is a
// symlink to this binary, which dispatches on its name.
const helperName = "git-remote-" + leak.HelperScheme

// pushCacheTTL is how long a ledger scan result is reused. One `bd dolt push`
// is several git pushes, and Dolt retries a refused one; the ledger cannot
// change meanwhile without changing the cache key.
const pushCacheTTL = 10 * time.Minute

// pushScanBudget is how long one ledger scan may hold up a push. Tests
// shorten it.
var pushScanBudget = 10 * time.Minute

// remoteHelper is git-remote-doneness: git runs it, with GIT_DIR set to the
// pushing repository, for a push to a URL that the pushInsteadOf rule
// `doneness leak install` writes routes through doneness::. It scans the
// ledger that owns the push and, only if it is clean, becomes the transport to
// the real remote's git-receive-pack. Anything else fails the push.
func remoteHelper(args []string, listPath string, stdin *os.File, stdout, stderr io.Writer, bd leak.BdRunner) error {
	fail := func(code int, format string, a ...any) error {
		_, _ = fmt.Fprintf(stderr, "doneness leak: ledger push refused: "+format+"\n", a...)
		return exitCode(code)
	}
	if len(args) != 2 {
		return fail(2, "git-remote-doneness takes <remote> <url>, as git passes them")
	}
	target := args[1]
	gitDir := os.Getenv("GIT_DIR")
	if gitDir == "" {
		return fail(2, "git did not set GIT_DIR, so the pushing ledger is unknown")
	}
	// The refusals outside the scan can name the remote's URL, a line git
	// sent, the ssh program, or the ledger's path and database, so withheld
	// shows each through the denylist, or with every name withheld where no
	// usable denylist loads.
	sshConfig, err := leak.ReadSSHConfig(gitDir)
	if err != nil {
		return fail(2, "%v", withheld(err, listPath))
	}
	for _, k := range leak.LocalRepoEnv {
		_ = os.Unsetenv(k)
	}
	if err := leak.HelperSession(stdin, stdout); err != nil {
		return fail(2, "%v", withheld(err, listPath))
	}
	if err := leak.CheckRemoteURL(target); err != nil {
		return fail(2, "%v", withheld(err, listPath))
	}
	root, err := leak.LedgerRoot(gitDir)
	if err != nil {
		return fail(2, "%v", withheld(err, listPath))
	}
	db, err := leak.PushDatabase(root, gitDir)
	if err != nil {
		return fail(2, "%v", withheld(err, listPath))
	}

	// The pushing process holds the ledger locked while the scan runs, so the
	// scan has a budget; running out refuses the push.
	ctx, stop := signalContext(pushScanBudget)
	defer stop()
	d, err := scanForPush(ctx, root, db, listPath, stderr, bd)
	var scope *leak.ScopeRefusal
	switch {
	case errors.Is(err, errFound):
		return exitCode(1)
	case errors.As(err, &scope):
		// Made before the scan, so a scan that then ran out of budget does
		// not hide what the user must delete.
		return fail(2, "%v", err)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fail(2, "the ledger scan did not finish within %s", pushScanBudget)
	case err != nil:
		return fail(2, "%v", err)
	}
	stop()

	// Only now, for a push that will go ahead, may git's variant probe run
	// the user's ssh program. Its refusals are shown through the denylist
	// the scan used, not one read again.
	argv, err := leak.ReceivePack(target, sshConfig, probeSSH)
	if err != nil {
		return fail(2, "%v", leak.Withhold(err, d))
	}
	if err := leak.Connected(stdout); err != nil {
		return fail(2, "%v", err)
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return fail(2, "%v", leak.Withhold(err, d))
	}
	// stdin and stdout are git's connection; from here they carry the
	// receive-pack protocol, so the transport takes them over whole.
	return syscall.Exec(path, argv, os.Environ())
}

// probeSSH runs git's ssh variant test: argv with no input or output, true
// when it exits 0. Tests replace it.
var probeSSH = func(argv []string) bool {
	return exec.Command(argv[0], argv[1:]...).Run() == nil
}

var errFound = errors.New("found")

// pushDolt gives the dolt CLI the push guard reads tags, branches, wisp
// commits, the issues with a committed version and the Dolt history with, or
// nil when there is none on PATH, and an error for one PATH finds only
// through a relative entry (leak.DoltOnPath). Tests replace it.
var pushDolt = func() (leak.DoltRunner, error) { return leak.DoltOnPath(exec.LookPath) }

// noDoltNotice is the line every push made without the dolt CLI prints,
// cached or not, so the checks it cannot make are not passed over in
// silence.
const noDoltNotice = "doneness leak: warning: no usable dolt on PATH, so the push guard does not check the ledger's Dolt tags, its branches beyond bd's own list, commits that hold wisp tables or Dolt history (see 'Limits' in the doneness README)"

// withheld is err, a refusal the helper makes outside the scan, shown
// through the denylist at listPath (the default where ""), or with every
// name it holds withheld, and a note saying why, where no usable denylist
// loads; the push is refused either way.
func withheld(err error, listPath string) error {
	d, _, lerr := loadPushList(listPath)
	if lerr == nil {
		return leak.Withhold(err, d)
	}
	shown := leak.Withhold(err, nil)
	if shown.Error() != err.Error() {
		return fmt.Errorf("%v (names withheld: the push guard found no usable denylist, as %v)", shown, leak.Withhold(lerr, nil))
	}
	return shown
}

// loadPushList loads the denylist at listPath (the default where "") and
// returns it with the bytes it was loaded from. The push guard is the one
// place doneness promises nothing is published unscanned, so a denylist it
// cannot use refuses the push, where every other mode warns and passes. A
// denylist that loaded is returned even with the error for one that has no
// patterns or changed while it was read, so the caller can print its
// warnings; it must not be used to withhold or scan.
func loadPushList(listPath string) (*leak.Denylist, []byte, error) {
	if listPath == "" {
		p, err := leak.DefaultPath()
		if err != nil {
			return nil, nil, leak.PushErr("the default denylist's path is unknown (%s), and the push guard does not publish a ledger it cannot scan", err.Error())
		}
		listPath = p
	}
	list, err := os.ReadFile(listPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, leak.PushErr("there is no denylist at %s, and the push guard does not publish a ledger it cannot scan", listPath)
	}
	d, err := leak.Load(listPath)
	if err != nil {
		return nil, nil, leak.PushErr("the denylist at %s could not be loaded, and the push guard does not publish a ledger it cannot scan: %s", listPath, err.Error())
	}
	if d.Len() == 0 {
		return d, nil, leak.PushErr("the denylist at %s has no patterns, and the push guard does not publish a ledger it cannot scan", listPath)
	}
	// The cache key holds the denylist's bytes, so they must be the bytes the
	// scan used: read them on both sides of the load, and refuse a change.
	if again, err := os.ReadFile(listPath); err != nil || !bytes.Equal(again, list) {
		return d, nil, leak.PushErr("the denylist changed while it was read; push again")
	}
	return d, list, nil
}

// scanForPush scans a copy of the ledger at root with the denylist at
// listPath, reusing a recent result for the same ledger state and denylist.
// db is the pushing Dolt database's directory relative to root. It reports
// findings on stderr and returns errFound for them, except where the push
// is refused for its scope (another branch, a tag, a wisp commit): the
// ledger is scanned and its findings reported all the same, but the
// *leak.ScopeRefusal is returned, and nothing is cached. It returns the denylist
// the scan used, for the refusals that follow a clean scan; nil when none
// loaded.
func scanForPush(ctx context.Context, root, db, listPath string, stderr io.Writer, bd leak.BdRunner) (*leak.Denylist, error) {
	// Nothing about the denylist is cached.
	d, list, err := loadPushList(listPath)
	if d != nil {
		for _, w := range d.Warnings() {
			_, _ = fmt.Fprintln(stderr, "doneness leak: warning:", w)
		}
	}
	if err != nil {
		return nil, err
	}
	return d, scanLoaded(ctx, root, db, d, list, stderr, bd)
}

// scanLoaded scans a copy of the ledger at root, as scanForPush does, with
// the denylist d, loaded from the bytes list, which the cache key holds.
func scanLoaded(ctx context.Context, root, db string, d *leak.Denylist, list []byte, stderr io.Writer, bd leak.BdRunner) error {
	shown := d.WithholdPath(root)

	// A dolt the guard will not run refuses before the cache is read: a
	// result cached by a dolt that ran is not this push's check.
	dolt, err := pushDolt()
	if err != nil {
		return err
	}
	if dolt == nil {
		_, _ = fmt.Fprintln(stderr, noDoltNotice)
	}
	cacheFile := ""
	if key, err := pushCacheKey(root, db, list, dolt != nil); err == nil {
		if dir, err := stateHome(); err == nil {
			cacheFile = filepath.Join(dir, "leak-push", key)
		}
	}
	if cacheFile != "" {
		if info, err := os.Stat(cacheFile); err == nil && time.Since(info.ModTime()) < pushCacheTTL {
			if b, err := os.ReadFile(cacheFile); err == nil {
				if text, ok := parseCached(b); ok {
					return reportPush(text, stderr)
				}
			}
		}
	}

	snap, err := leak.Snapshot(root, os.TempDir())
	if err != nil {
		return leak.Withhold(err, d)
	}
	defer func() { _ = os.RemoveAll(snap) }()
	// The pushing database was checked against the live metadata.json, but
	// the scan reads the copy's, which may have changed since.
	switch again, err := leak.LedgerDatabase(snap); {
	case err != nil:
		return fmt.Errorf("checking the ledger at %s: %w", shown, leak.Withhold(err, d))
	case again != db:
		return fmt.Errorf("the ledger at %s changed which Dolt database bd reads while the push ran; push again", shown)
	}
	if err := leak.IsolateSnapshot(snap, db); err != nil {
		return leak.Withhold(err, d)
	}
	// The copy is scanned read-only and without auto-push, so the scan can
	// never publish anything itself.
	sandboxed := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		return bd(ctx, dir, append([]string{"--sandbox", "--readonly"}, args...)...)
	}
	// The scan must read the copy and nothing else, so no BEADS_* or BD_*
	// setting from the pushing process may point bd somewhere: bd and dolt
	// run with only scanEnv. The rest comes back for the transport.
	restore := isolateEnv(scanEnv)
	defer restore()
	// A scope refusal (another branch, a tag, a wisp commit) still scans the
	// branch bd reads, so its findings come with the refusal and not only
	// once the user has cleared it. Nothing is cached either way.
	scopeErr := leak.PushScope(ctx, snap, filepath.Join(snap, db), d, sandboxed, dolt)
	var scope *leak.ScopeRefusal
	if scopeErr != nil && !errors.As(scopeErr, &scope) {
		return fmt.Errorf("checking the ledger at %s: %w", shown, scopeErr)
	}
	// A refusal made before dolt was checked against bd's branch leaves dolt
	// unvouched for: the scan then reads with bd alone.
	if scope != nil && !scope.DoltChecked() && dolt != nil {
		dolt = nil
		_, _ = fmt.Fprintln(stderr, "doneness leak: warning: the ledger's Dolt history was not scanned, as the push was refused before dolt was checked")
	}
	findings, stopped := scanSnapshot(ctx, snap, db, d, sandboxed, dolt, stderr)
	if scopeErr != nil {
		_, _ = io.WriteString(stderr, pushReport(findings, shown, " before the scan stopped"))
		if stopped != nil {
			_, _ = fmt.Fprintf(stderr, "doneness leak: warning: %s at %s did not finish, so it may hold more: %v\n", stopped.what, shown, leak.Withhold(stopped.err, d))
		}
		return fmt.Errorf("checking the ledger at %s: %w", shown, scopeErr)
	}
	if stopped != nil {
		// Report what the scan found before it stopped, a budget that ran
		// out included: those must go too, whatever else is wrong.
		_, _ = io.WriteString(stderr, pushReport(findings, shown, " before the scan stopped"))
		return fmt.Errorf("%s at %s: %w", stopped.what, shown, stopped.err)
	}
	text := pushReport(findings, shown, "")
	if cacheFile != "" {
		writeCached(cacheFile, text)
	}
	return reportPush(text, stderr)
}

// scanStop is why a scan stopped: what it was scanning, and the error.
type scanStop struct {
	what string
	err  error
}

// scanSnapshot scans the isolated copy snap of the ledger: its issues with
// bd, and with dolt its Dolt history. It returns what it found, before a
// stop included, and the stop, nil where the scan finished.
func scanSnapshot(ctx context.Context, snap, db string, d *leak.Denylist, sandboxed leak.BdRunner, dolt leak.DoltRunner, stderr io.Writer) ([]leak.Finding, *scanStop) {
	// With dolt, one query says which issues have a committed version, so a
	// wisp costs no bd history call; without it, each issue takes one. An
	// answer that cannot be read costs time, so the guard says why, unless
	// the budget is spent, which stops the scan with its own refusal.
	var committed leak.CommittedIDs
	if dolt != nil {
		read := leak.DoltCommittedIDs(filepath.Join(snap, db), dolt)
		committed = func(ctx context.Context) (map[string]bool, error) {
			ids, err := read(ctx)
			if err != nil && ctx.Err() == nil {
				_, _ = fmt.Fprintln(stderr, "doneness leak: warning: could not read which issues have a committed version, so every issue's history is read with bd history:", leak.Withhold(err, d))
			}
			return ids, err
		}
	}
	findings, err := leak.BeadsWithCommitted(ctx, snap, d, sandboxed, committed)
	if err != nil {
		return findings, &scanStop{"scanning the ledger", err}
	}
	// A push publishes every commit's rows, deleted issues and bd's other
	// tables included, which bd does not show.
	if dolt != nil {
		hist, err := leak.DoltHistory(ctx, filepath.Join(snap, db), d, dolt, findings)
		findings = append(findings, hist...)
		if err != nil {
			return findings, &scanStop{"scanning the ledger's Dolt history", err}
		}
	}
	return findings, nil
}

// scanEnv is the environment the scan runs bd and dolt with: enough to find
// them and their temporary and home directories, and no BEADS_* or BD_*
// setting (bd 1.3.4 reads both, and BD_DB moves the database it opens).
var scanEnv = []string{"PATH", "HOME", "TMPDIR"}

// isolateEnv clears this process's environment but for the variables named
// in keep, and returns a function that puts the whole environment back. The
// helper is one goroutine running one command at a time, so the commands
// the scan starts in between inherit only keep.
func isolateEnv(keep []string) (restore func()) {
	saved := os.Environ()
	kept := map[string]string{}
	for _, k := range keep {
		if v, ok := os.LookupEnv(k); ok {
			kept[k] = v
		}
	}
	os.Clearenv()
	for k, v := range kept {
		_ = os.Setenv(k, v)
	}
	return func() {
		os.Clearenv()
		for _, kv := range saved {
			if k, v, ok := strings.Cut(kv, "="); ok {
				_ = os.Setenv(k, v)
			}
		}
	}
}

// pushReport is the push guard's report of findings in the ledger at shown,
// or "" for none. partial qualifies the count of a scan that stopped early,
// which may have more.
func pushReport(findings []leak.Finding, shown, partial string) string {
	if len(findings) == 0 {
		return ""
	}
	text := fmt.Sprintf("doneness leak: ledger push refused: %d finding(s) in the ledger at %s%s. A push publishes the ledger's whole history, so editing or deleting the bead does not clear it; the text must be rewritten out of the history first (see 'Limits' in the doneness README):\n", len(findings), shown, partial)
	for _, f := range findings {
		text += "  " + f.String() + "\n"
	}
	return text
}

// A cached result is cacheClean, or cacheFindings followed by the report.
// Anything else, an empty or cut-short file included, is not a result, so a
// write that failed part way makes the next push scan again.
const (
	cacheClean    = "doneness-push-cache v1 clean\n"
	cacheFindings = "doneness-push-cache v1 findings\n"
)

func parseCached(b []byte) (text string, ok bool) {
	s := string(b)
	if s == cacheClean {
		return "", true
	}
	if rest, found := strings.CutPrefix(s, cacheFindings); found && rest != "" {
		return rest, true
	}
	return "", false
}

// writeCached stores a result whole or not at all: it is written to a
// temporary file in the cache directory and renamed into place. A failure
// leaves no entry, which costs the next push a scan and nothing else.
func writeCached(file, text string) {
	dir := filepath.Dir(file)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	content := cacheClean
	if text != "" {
		content = cacheFindings + text
	}
	tmp, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return
	}
	_, werr := tmp.WriteString(content)
	serr := tmp.Sync()
	if cerr := tmp.Close(); werr != nil || serr != nil || cerr != nil || os.Rename(tmp.Name(), file) != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	pruneCache(dir)
}

// pruneCache removes results older than pushCacheTTL, which no push reads
// again, so the cache holds only the last few ledger states.
func pruneCache(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) >= pushCacheTTL {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func reportPush(text string, stderr io.Writer) error {
	if text == "" {
		return nil
	}
	_, _ = io.WriteString(stderr, text)
	return errFound
}

// selfStamp identifies this build of doneness, so a rebuilt scanner does not
// reuse an older one's results.
func selfStamp() []byte {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	info, err := os.Stat(exe)
	if err != nil {
		return nil
	}
	return fmt.Appendf(nil, "%s %d %d", exe, info.Size(), info.ModTime().UnixNano())
}

const installUsage = `usage: doneness leak install [--apply | --check] [--bin <dir>]

Guards this ledger's git remotes at publish time. For each Dolt remote of the
ledger in the current directory that is a git remote (git+ssh://, git+file://),
it adds to the global git config

    url."doneness::<url>".pushInsteadOf = <url>

so every push to it, whoever makes it (bd dolt push, bd sync, bd's
auto-push, bops, dolt), goes through git-remote-doneness, which scans the
ledger first. It also links git-remote-doneness to this binary in --bin,
which must be on PATH: a push that cannot find the helper fails. The link
points at the doneness on PATH when that is this binary, else at this binary
as it was run, with symlinks left unresolved, so a package manager's PATH
symlink is linked and not the versioned directory an upgrade deletes; --bin
defaults to that path's directory.

Without --apply it prints what it would do. --check prints the same report.
Both exit 1 unless the guard is fully in place: every Dolt remote is a git
remote with the rule, the helper link points at this binary and is the one
first on PATH, and the denylist has patterns.

flags:`

// selfExecutable is os.Executable. Tests replace it.
var selfExecutable = os.Executable

// helperTarget is the absolute path the helper link points at: the doneness
// on PATH when it is this binary, else this binary as it was run. Neither is
// resolved, because a package manager's PATH entry is a symlink into a
// versioned directory that the next upgrade deletes; os.Executable already
// gives the resolved path on Linux, so the PATH lookup comes first.
func helperTarget() (string, error) {
	exe, err := selfExecutable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return "", err
	}
	if p, err := exec.LookPath("doneness"); err == nil {
		if abs, err := filepath.Abs(p); err == nil && linksTo(abs, exe) {
			return abs, nil
		}
	}
	return exe, nil
}

// sameDir reports whether a and b are the same directory, however each is
// spelled: a PATH entry may reach --bin through a symlink.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

type doltRemote struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// leakInstall is `doneness leak install`.
func leakInstall(args []string, listPath string, stdout, stderr io.Writer, bd leak.BdRunner) error {
	fl := newFlags("doneness leak install", installUsage)
	fl.SetOutput(stderr)
	apply := fl.Bool("apply", false, "write the git config and the helper link")
	check := fl.Bool("check", false, "report whether the guard is in place; exit 1 if not")
	bin := fl.String("bin", "", "directory for the git-remote-doneness link (default: the linked doneness's directory)")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitCode(2)
	}
	if fl.NArg() != 0 || *apply && *check {
		fl.Usage()
		return exitCode(2)
	}
	say := func(format string, a ...any) { _, _ = fmt.Fprintf(stdout, format+"\n", a...) }
	failure := func(format string, a ...any) error {
		_, _ = fmt.Fprintf(stderr, "doneness leak install: "+format+"\n", a...)
		return exitCode(2)
	}

	ctx, stop := signalContext(time.Minute)
	defer stop()
	wd, err := os.Getwd()
	if err != nil {
		return failure("%v", err)
	}
	out, err := bd(ctx, wd, "dolt", "remote", "list", "--json")
	if err != nil {
		return failure("listing the ledger's remotes: %v", err)
	}
	var remotes []doltRemote
	if err := json.Unmarshal(out, &remotes); err != nil {
		return failure("reading the ledger's remotes: %v", err)
	}
	if len(remotes) == 0 {
		return failure("the ledger in %s has no Dolt remote, so there is nothing to guard", wd)
	}

	rulesOut, _ := exec.CommandContext(ctx, "git", "config", "--global", "--get-regexp", `^url\..*\.pushinsteadof$`).Output()
	rules := leak.ParsePushRules(string(rulesOut))

	exe, err := helperTarget()
	if err != nil {
		return failure("%v", err)
	}
	if *bin == "" {
		*bin = filepath.Dir(exe)
	}
	if *bin == "~" || strings.HasPrefix(*bin, "~/") {
		return failure("--bin %s starts with ~, which the shell did not expand; give the directory in full", *bin)
	}
	// A relative --bin would be compared as text with the absolute PATH entry
	// and linked against the working directory, so it is made absolute.
	if *bin, err = filepath.Abs(*bin); err != nil {
		return failure("%v", err)
	}
	link := filepath.Join(*bin, helperName)

	missing := 0
	for _, r := range remotes {
		u, ok := leak.GitRemoteURL(r.URL)
		if !ok {
			say("UNGUARDED %s: %s is not a git remote, which no git setting can guard; push the ledger only to git+ssh:// remotes", r.Name, r.URL)
			missing++
			continue
		}
		if err := leak.CheckRemoteURL(u); err != nil {
			say("UNGUARDED %s: %v", r.Name, err)
			missing++
			continue
		}
		want := leak.HelperURL(u)
		switch got, ok := rules[u]; {
		case ok && got == want:
			say("OK        %s: pushes to %s go through doneness", r.Name, u)
		case ok:
			say("CONFLICT  %s: the global git config already rewrites pushes to %s (to %s); remove that rule first", r.Name, u, got)
			missing++
		case *apply:
			key := "url." + want + ".pushInsteadOf"
			if out, err := exec.CommandContext(ctx, "git", "config", "--global", "--add", key, u).CombinedOutput(); err != nil {
				return failure("git config: %v: %s", err, strings.TrimSpace(string(out)))
			}
			say("ADDED     %s: pushes to %s now go through doneness", r.Name, u)
		default:
			say("TO ADD    %s: git config --global --add %q %q", r.Name, "url."+want+".pushInsteadOf", u)
			missing++
		}
	}

	switch target, err := os.Readlink(link); {
	case err == nil && linkCurrent(link, target, exe):
		say("OK        %s -> %s", link, target)
	case err == nil && !linksTo(link, exe) && !staleLink(link, target):
		say("CONFLICT  %s points at %s, not %s; remove it, then run install again", link, target, exe)
		missing++
	case *apply && err == nil:
		// A link left by an older or moved doneness binary, or one naming
		// the versioned file this binary resolves to, is replaced.
		if err := placeLink(exe, link); err != nil {
			return failure("%v", err)
		}
		say("RELINKED  %s -> %s (was %s)", link, exe, target)
	case err == nil:
		say("TO LINK   %s -> %s (now %s)", link, exe, target)
		missing++
	case *apply && errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(*bin, 0o755); err != nil {
			return failure("%v", err)
		}
		if err := placeLink(exe, link); err != nil {
			return failure("%v", err)
		}
		say("LINKED    %s -> %s", link, exe)
	case errors.Is(err, os.ErrNotExist):
		say("TO LINK   %s -> %s", link, exe)
		missing++
	default:
		return failure("%s exists and is not a symlink; move it away first", link)
	}
	if found, err := exec.LookPath(helperName); err != nil {
		say("NOT FOUND %s is not on PATH, so every guarded push fails until %s is on PATH", helperName, *bin)
		missing++
	} else if !sameDir(filepath.Dir(found), *bin) {
		say("SHADOWED  git runs %s, not %s", found, link)
		missing++
	}

	// The helper refuses every push without a denylist it can use, so a
	// missing one is reported here, before a push finds out.
	if listPath == "" {
		if p, err := leak.DefaultPath(); err == nil {
			listPath = p
		}
	}
	d, err := leak.Load(listPath)
	switch {
	case err != nil:
		say("NO LIST   %v, so every guarded push is refused until it exists", err)
		missing++
	case d.Len() == 0:
		say("NO LIST   %s has no patterns, so every guarded push is refused until it has", listPath)
		missing++
	default:
		say("OK        denylist %s (%d patterns)", d.WithholdPath(listPath), d.Len())
	}
	if err == nil {
		for _, w := range d.Warnings() {
			say("WARN      %s", w)
		}
	}

	if *apply {
		if missing > 0 {
			return exitCode(1)
		}
		return nil
	}
	if missing > 0 {
		if !*check {
			say("Run with --apply to make these changes.")
		}
		return exitCode(1)
	}
	return nil
}

// staleLink reports whether a helper link's target is one install may
// replace: it no longer exists (an upgrade removed it), or it is another
// doneness binary. The link itself is followed, so a relative target is
// resolved as the kernel resolves it: against the link's own directory,
// with symlinked directories followed before "..". A target that cannot be
// checked (permission, a loop) is not stale: it may be live.
func staleLink(link, target string) bool {
	if _, err := os.Stat(link); err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return filepath.Base(target) == "doneness"
}

// placeLink makes link a symlink to exe. It writes the new link under a
// temporary name no other install uses and renames it into place, so a push
// never finds the helper missing and two installs at once both succeed.
func placeLink(exe, link string) error {
	tmp := fmt.Sprintf("%s.%d.%d.tmp", filepath.Join(filepath.Dir(link), "."+filepath.Base(link)), os.Getpid(), time.Now().UnixNano())
	if err := os.Symlink(exe, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// linkCurrent reports whether an existing helper link, whose target is
// target, already points at exe as install would write it. Where exe is
// itself a symlink (a package manager's PATH entry), the link must name that
// symlink, however it spells it, not the file it resolves to today: that
// file sits in a versioned directory the next upgrade deletes.
func linkCurrent(link, target, exe string) bool {
	if target == exe {
		return true
	}
	if !linksTo(link, exe) {
		return false
	}
	ei, err := os.Lstat(exe)
	if err != nil {
		return false
	}
	if ei.Mode()&fs.ModeSymlink == 0 {
		return true
	}
	if !filepath.IsAbs(target) {
		// The kernel resolves a relative target from the link's real
		// directory, so ".." is taken after any symlinked directory.
		dir, err := filepath.EvalSymlinks(filepath.Dir(link))
		if err != nil {
			return false
		}
		target = filepath.Join(dir, target)
	}
	ti, err := os.Lstat(target)
	return err == nil && ti.Mode()&fs.ModeSymlink != 0 && os.SameFile(ti, ei)
}

// linksTo reports whether link resolves to the same file as exe, however
// the link spells its target.
func linksTo(link, exe string) bool {
	a, err := os.Stat(link)
	if err != nil {
		return false
	}
	b, err := os.Stat(exe)
	return err == nil && os.SameFile(a, b)
}

// stateHome is doneness's state directory, as the gate uses it:
// $XDG_STATE_HOME/doneness, else ~/.local/state/doneness.
func stateHome() (string, error) {
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "doneness"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "doneness"), nil
}

// pushCacheKey names the cached result for a ledger state, the pushing
// database db (relative to root) and the denylist. It records whether dolt
// could check tags, wisp commits and the Dolt history, so a clean result
// cached without that check does not stand once dolt is found.
func pushCacheKey(root, db string, list []byte, doltChecked bool) (string, error) {
	mode := []byte("dolt unchecked")
	if doltChecked {
		mode = []byte("dolt checked")
	}
	return leak.LedgerKey(root, list, selfStamp(), mode, []byte(db))
}
