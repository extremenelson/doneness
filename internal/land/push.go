package land

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/extremenelson/doneness/internal/leak"
	"github.com/extremenelson/doneness/internal/protocol"
)

// head is the checked-out branch as an earlier command on the line leaves it.
type head struct {
	branch   string
	upstream string // the branch it was set to track, "" to ask git
	unknown  bool
}

// heads are the branches a line may leave a work tree on.
type heads struct {
	all     []head // the branch each switch asked for, in order
	sure    bool   // the last one succeeded, or what follows does not run
	depth   int    // how many groups deep its status counts
	nested  bool   // it ran in a group that has ended
	chained bool   // an && at that depth follows it
}

// separate takes in a separator read depth groups deep. One deeper than the
// switch runs only where the switch succeeded, or changes nothing if it is ahead
// of it. A pipe hides the switch's failure only within its own pipeline: after
// an && it belongs to a later one.
func (at *heads) separate(sep string, depth int) {
	switch {
	case depth > at.depth:
	case sep == "&&":
		at.chained = true
	case (sep == "|" || sep == "|&") && at.chained:
	default:
		at.sure = false
	}
}

// gitOut runs a git command that only reads, in dir. A setting or ref that is
// not there is "", not an error.
func (h *hook) gitOut(dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(h.ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return strings.TrimSpace(string(out)), err
}

// root is dir's work tree, or dir itself outside one.
func (h *hook) root(dir string) string {
	if top, err := h.gitOut(dir, "rev-parse", "--show-toplevel"); err == nil && top != "" {
		return top
	}
	return dir
}

// setHead records that a switch left dir's work tree on to. It returns nil
// where dir is not known.
func (h *hook) setHead(dir string, to head) *heads {
	if dir == "" {
		return nil
	}
	root := h.root(dir)
	if h.heads[root] == nil {
		h.heads[root] = &heads{}
	}
	at := h.heads[root]
	*at = heads{all: append(at.all, to), sure: !h.negated, depth: len(h.groups)}
	return at
}

// headsAt are the branches a push from dir may find checked out, the likeliest
// first. A nil one is the branch git reports now.
func (h *hook) headsAt(dir string) []*head {
	at := h.heads[h.root(dir)]
	if at == nil {
		return []*head{nil}
	}
	var out []*head
	for i := len(at.all) - 1; i >= 0; i-- {
		out = append(out, &at.all[i])
		if at.sure {
			return out
		}
	}
	return append(out, nil)
}

// toplevel is the one command a cd is read through, since agents write it often.
const toplevel = "git rev-parse --show-toplevel"

// cd is the directory a cd with args leads to, "" when not known.
func (h *hook) cd(args []leak.Word) string {
	for len(args) > 0 && strings.HasPrefix(args[0].Text, "-") && args[0].Text != "-" {
		args = args[1:]
	}
	if len(args) != 1 {
		return ""
	}
	// Unquoted, the substitution is the next command.
	if h.dir != "" && (args[0].Text == "$("+toplevel+")" || args[0].Substitution() && h.toplevelNext) {
		return h.root(h.dir)
	}
	return resolve(h.dir, args[0])
}

// resolve is the directory w names from dir, "" when that cannot be read.
func resolve(dir string, w leak.Word) string {
	p := w.Text
	if w.Dyn || p == "" || p == "-" || strings.ContainsAny(p, "*?[") {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return filepath.Join(home, p[1:])
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, p)
}

// pushKeyRE is a git setting that decides where a push goes.
var pushKeyRE = regexp.MustCompile(`(?i)^(?:push|remote|branch|url|alias|include|includeif)\.`)

// git judges one git command. fed is set when it takes more arguments from
// xargs.
func (h *hook) git(args []leak.Word, fed bool) string {
	dir, odd := h.dir, h.configMoved
	restages := false // a setting given with -c changes what git stages
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i].Text, "-"); i++ {
		name, val, attached := strings.Cut(args[i].Text, "=")
		value := leak.Word{Text: val, Dyn: args[i].Dyn}
		switch name {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--super-prefix", "--attr-source":
			if !attached && i+1 < len(args) {
				i++
				value = args[i]
			}
		}
		switch name {
		case "-C":
			dir = resolve(dir, value)
		case "--git-dir", "--work-tree", "--namespace":
			dir = ""
		case "-c", "--config-env":
			odd = odd || value.Dyn || pushKeyRE.MatchString(value.Text)
			restages = restages || value.Dyn || stagingKeyRE.MatchString(value.Text)
		}
	}
	if i >= len(args) {
		return ""
	}
	sub, args := args[i], args[i+1:]
	if sub.Dyn {
		return reasonUnread
	}
	if restages {
		h.changes("git -c")
	}
	switch sub.Text {
	case "commit":
		return h.commit(dir, args, fed)
	case "add", "stage":
		h.add(dir, args, fed)
	case "push":
		return h.push(dir, args, odd, fed)
	case "checkout", "switch":
		h.checkout(dir, sub.Text, args, fed)
	case "branch":
		p := options{long: []string{"--set-upstream-to"}, short: "u"}.parse(args)
		if p.has("-u", "--set-upstream-to", "--unset-upstream", "-m", "-M", "--move") {
			h.setHead(dir, head{unknown: true})
		}
	case "config":
		p := options{long: []string{"--file", "--type", "--default"}, short: "f"}.parse(args)
		reads := p.has("--get", "--get-all", "--get-regexp", "--list", "-l") ||
			len(p.pos) > 0 && (p.pos[0].Text == "get" || p.pos[0].Text == "list")
		if !reads && slices.ContainsFunc(p.pos, func(w leak.Word) bool { return w.Dyn || pushKeyRE.MatchString(w.Text) }) {
			h.configMoved = h.configMoved || len(p.pos) > 1 || len(p.opts) > 0
		}
		if !reads && (p.has("-f", "--file") || (len(p.pos) > 1 || len(p.opts) > 0) &&
			slices.ContainsFunc(p.pos, func(w leak.Word) bool { return w.Dyn || stagingKeyRE.MatchString(w.Text) })) {
			h.changes("git config") // the file may be one that is committed, such as .gitmodules
		}
	default:
		if !quietGit[sub.Text] {
			h.changes("git " + sub.Text)
		}
	}
	return ""
}

var newBranchFlags = []string{"-b", "-B", "-c", "-C", "--create", "--force-create", "--orphan"}

// checkout records the branch a checkout or switch leaves checked out. What
// xargs adds to a fed one is the branch where none is named yet, else files.
func (h *hook) checkout(dir, sub string, args []leak.Word, fed bool) {
	o := options{long: []string{"--orphan", "--conflict", "--pathspec-from-file"}, short: "bB"}
	if sub == "switch" {
		o = options{long: []string{"--create", "--force-create", "--orphan", "--conflict"}, short: "cC"}
	}
	p := o.parse(args)
	if !p.has("-b", "-B", "-c", "-C", "--create", "--force-create") || len(p.pos) > 0 {
		h.changes("git " + sub) // a new branch from here moves no file
	}
	// tracked is the branch a start point such as origin/main would track.
	tracked := func(w leak.Word) string {
		_, b, _ := strings.Cut(strings.TrimPrefix(w.Text, "refs/remotes/"), "/")
		return b
	}
	if created := p.values(newBranchFlags...); len(created) > 0 {
		to := head{branch: created[0].Text, unknown: created[0].Dyn}
		if len(p.pos) > 0 && !p.has("--no-track", "--orphan") {
			to.upstream = tracked(p.pos[0])
		}
		h.setHead(dir, to)
		return
	}
	if fed && len(p.pos) == 0 && !p.ended && !p.has("--ours", "--theirs") {
		h.setHead(dir, head{unknown: true})
		return
	}
	if len(p.pos) != 1 || p.pos[0].Text == "HEAD" || p.has("--ours", "--theirs") ||
		p.ended && (fed || args[len(args)-1].Text != "--") {
		return // files, or no change of branch
	}
	b := p.pos[0]
	switch {
	case b.Text == "{}" || b.Text == "%": // the usual words for what xargs -I gives
		h.setHead(dir, head{unknown: true})
	case b.Dyn || strings.HasPrefix(b.Text, "-") || strings.HasPrefix(b.Text, "@{"):
		h.setHead(dir, head{unknown: true})
	case p.has("-t", "--track"):
		h.setHead(dir, head{branch: tracked(b), upstream: tracked(b)})
	case dir != "":
		// The word may name a file. It is a branch where git knows one of that
		// very name: for docs, for-each-ref lists docs/new too.
		out, err := h.gitOut(dir, "for-each-ref", "--format=%(refname)", "refs/heads/"+b.Text, "refs/remotes/*/"+b.Text)
		refs := strings.Fields(out)
		local := sub == "switch" || err != nil || slices.Contains(refs, "refs/heads/"+b.Text)
		if !local && !slices.ContainsFunc(refs, func(ref string) bool {
			return strings.HasPrefix(ref, "refs/remotes/") && strings.HasSuffix(ref, "/"+b.Text)
		}) {
			return
		}
		at := h.setHead(dir, head{branch: b.Text})
		// Known on a remote only, git may take it for a file of that name. A
		// fed one switches only where xargs is given nothing.
		if _, err := os.Lstat(filepath.Join(dir, b.Text)); fed || !local && err == nil {
			at.sure = false
		}
	}
}

var pushOptions = options{
	long:   []string{"--push-option", "--repo", "--receive-pack", "--exec", "--recurse-submodules"},
	plain:  []string{"--no-verify", "--no-verbose", "--mirror", "--all", "--branches", "--delete", "--tags", "--progress", "--prune", "--porcelain"},
	short:  "o",
	abbrev: true,
}

// autoMergeOption reports whether a GitLab push option merges or arms
// auto-merge.
func autoMergeOption(o string) bool {
	key, val, _ := strings.Cut(strings.ToLower(o), "=")
	return (strings.HasSuffix(key, "auto_merge") || strings.HasSuffix(key, "merge_when_pipeline_succeeds")) && val != "false"
}

// push judges one push, for each branch it may find checked out.
func (h *hook) push(dir string, args []leak.Word, odd, fed bool) string {
	p := pushOptions.parse(args)
	if p.has("--no-verify") {
		return reasonNoVerify
	}
	for _, o := range p.values("-o", "--push-option") {
		if autoMergeOption(o.Text) || quickMerge(o) {
			return reasonMerge
		}
		if built(o) || o.Substitution() {
			return reasonUnread
		}
	}
	lost := slices.ContainsFunc(args, leak.Word.Substitution)
	if p.unread || fed || lost || slices.ContainsFunc(p.pos, func(w leak.Word) bool { return w.Dyn }) {
		return reasonUnread
	}
	if p.has("--mirror", "--all", "--branches") {
		return "it pushes every branch, the target branch with them. " + pushOwn
	}
	if dir == "" {
		return reasonWhere
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return "the directory it pushes from does not exist yet. Run the push as its own command, once it does"
	}
	if out, err := h.gitOut(dir, "rev-parse", "--git-dir"); err != nil || out == "" {
		return reasonWhere
	}
	var remote string
	for _, w := range p.values("--repo") {
		remote = w.Text
	}
	if len(p.pos) > 0 {
		remote = p.pos[0].Text
		p.pos = p.pos[1:]
	}
	for i, at := range h.headsAt(dir) {
		r := &route{hook: h, dir: dir, remote: remote, at: at, odd: odd, deletes: p.has("--delete", "-d")}
		var reason string
		switch {
		case len(p.pos) > 0:
			reason = r.named(p.pos)
		case p.has("--tags"): // the tags and nothing else
		default:
			reason = r.implied()
		}
		switch {
		case r.err != nil:
			return fmt.Sprintf("this hook cannot tell where it pushes: %v", r.err)
		case reason != "" && i > 0:
			return "if the branch switch before it fails, " + reason +
				". Join the two with &&, or run the push as its own command"
		case reason != "":
			return reason
		}
	}
	return ""
}

const pushOwn = "Push your own branch by name, and open a merge request for a human to merge"

// route works out where one push goes. The first error stops it, and refuses
// the push.
type route struct {
	*hook
	dir     string
	remote  string // "" until the default remote is looked up
	at      *head  // the branch checked out, nil to ask git
	odd     bool   // the line changes push settings, so git's answers may not hold
	deletes bool
	err     error
}

func (r *route) out(args ...string) string {
	if r.err != nil {
		return ""
	}
	out, err := r.gitOut(r.dir, args...)
	r.err = err
	return out
}

func (r *route) config(key string) []string {
	out := r.out("config", "--get-all", key)
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// last is a setting's value, the last one given winning.
func (r *route) last(key string) string {
	if v := r.config(key); len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

// current is the branch checked out when the push runs, "" when detached.
func (r *route) current() (h head, known bool) {
	if r.at != nil {
		return *r.at, !r.at.unknown
	}
	return head{branch: r.out("symbolic-ref", "--quiet", "--short", "HEAD")}, true
}

// upstreams are the remote branches that branch tracks.
func (r *route) upstreams(branch string) []string {
	if r.at != nil && r.at.branch == branch && r.at.upstream != "" {
		return []string{r.at.upstream}
	}
	return r.config("branch." + branch + ".merge")
}

func (r *route) mode() string {
	if m := strings.ToLower(r.last("push.default")); m != "" {
		return m
	}
	return "simple"
}

// protected are the branches only a human's merge may move: the protocol
// file's target branch and the remote's default branch.
func (r *route) protected() []string {
	var target string
	text, err := os.ReadFile(filepath.Join(r.root(r.dir), protocol.File))
	if err == nil {
		target = protocol.Parse(text).Branch()
	} else if !errors.Is(err, fs.ErrNotExist) && r.err == nil {
		r.err = err
	}
	if strings.HasPrefix(target, "<") { // a placeholder left in the file
		target = ""
	}
	var def string
	for _, remote := range []string{r.remote, "origin"} {
		prefix := "refs/remotes/" + remote + "/"
		if def == "" && remoteName.MatchString(remote) {
			def = strings.TrimPrefix(r.out("symbolic-ref", "--quiet", prefix+"HEAD"), prefix)
		}
	}
	switch {
	case def != "" && target != "":
		return []string{target, def}
	case def != "":
		return []string{def}
	case target != "":
		return []string{target, "main", "master"}
	}
	if r.err == nil {
		r.err = errors.New("neither the target branch nor the remote's default branch is known here. Run " +
			"`git remote set-head origin --auto`, or give docs/agent-protocol.md a Target branch line")
	}
	return nil
}

// remoteName is a remote's name, not a URL or a path.
var remoteName = regexp.MustCompile(`^[\w-][\w./-]*$`)

// reach refuses a push that lands on a protected branch.
func (r *route) reach(dsts ...string) string {
	protected := r.protected()
	for _, dst := range dsts {
		dst = strings.TrimPrefix(strings.TrimPrefix(dst, "refs/"), "heads/")
		if dst == "HEAD" { // the remote's HEAD is its default branch
			return "it pushes to the remote's HEAD, its default branch. " + pushOwn
		}
		before, after, glob := strings.Cut(dst, "*")
		for _, b := range protected {
			if dst == b || glob && len(b) >= len(before)+len(after) && strings.HasPrefix(b, before) && strings.HasSuffix(b, after) {
				return fmt.Sprintf("it pushes to %s, the target branch or the default branch. %s", b, pushOwn)
			}
		}
	}
	return ""
}

const matching = "it pushes every branch the remote also has, the target branch with them. " + pushOwn

// named judges the refspecs given on the command line.
func (r *route) named(refs []leak.Word) string {
	for i := 0; i < len(refs); i++ {
		ref := strings.TrimPrefix(refs[i].Text, "+")
		if ref == "tag" && i+1 < len(refs) { // tag <name>
			i++
			continue
		}
		if reason := r.refspec(ref, true); reason != "" {
			return reason
		}
	}
	return ""
}

// refspec judges one refspec. mapped is set where git looks a name without a
// destination up in the push settings.
func (r *route) refspec(ref string, mapped bool) string {
	src, dst, _ := strings.Cut(ref, ":")
	switch {
	case ref == ":":
		return matching
	case strings.HasPrefix(ref, "^"):
		return ""
	case dst != "":
		return r.reach(dst)
	}
	if mapped && r.odd {
		return reasonAlone
	}
	if src == "HEAD" || src == "@" {
		h, known := r.current()
		if !known {
			return reasonAlone
		}
		if h.branch == "" {
			return "" // detached: git refuses the push
		}
		src = h.branch
	}
	src = strings.TrimPrefix(strings.TrimPrefix(src, "refs/"), "heads/")
	if !mapped || r.deletes {
		return r.reach(src)
	}
	if to := r.mapped(src); len(to) > 0 {
		return r.reach(to...)
	}
	if m := r.mode(); m == "upstream" || m == "tracking" {
		if up := r.upstreams(src); len(up) > 0 {
			return r.reach(up...)
		}
	}
	return r.reach(src)
}

// mapped is where remote.<name>.push sends branch, if it says.
func (r *route) mapped(branch string) []string {
	var out []string
	for _, spec := range r.config("remote." + r.remote + ".push") {
		src, dst, ok := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
		src = strings.TrimPrefix(strings.TrimPrefix(src, "refs/"), "heads/")
		before, after, glob := strings.Cut(src, "*")
		switch {
		case !ok || dst == "":
		case src == branch:
			out = append(out, dst)
		case glob && len(branch) >= len(before)+len(after) && strings.HasPrefix(branch, before) && strings.HasSuffix(branch, after):
			out = append(out, strings.Replace(dst, "*", branch[len(before):len(branch)-len(after)], 1))
		}
	}
	return out
}

// implied judges a push that names no refspec: git's settings, the current
// branch and its upstream decide where it goes.
func (r *route) implied() string {
	cur, known := r.current()
	if !known || r.odd {
		return reasonAlone
	}
	if r.remote == "" {
		for _, key := range []string{"branch." + cur.branch + ".pushRemote", "remote.pushDefault", "branch." + cur.branch + ".remote"} {
			if r.remote == "" {
				r.remote = r.last(key)
			}
		}
		if r.remote == "" {
			r.remote = "origin"
		}
	}
	if m := r.last("remote." + r.remote + ".mirror"); strings.EqualFold(m, "true") {
		return matching
	}
	if specs := r.config("remote." + r.remote + ".push"); len(specs) > 0 {
		for _, s := range specs {
			if reason := r.refspec(strings.TrimPrefix(s, "+"), false); reason != "" {
				return reason
			}
		}
		return ""
	}
	mode := r.mode()
	if mode == "matching" {
		return matching
	}
	if mode == "nothing" || cur.branch == "" {
		return "" // git refuses the push itself
	}
	switch mode {
	case "current":
		return r.reach(cur.branch)
	case "upstream", "tracking":
		return r.reach(r.upstreams(cur.branch)...)
	}
	// simple pushes to the branch of the same name, and only where that is the
	// upstream. One whose upstream is the target is refused here too: git
	// would refuse it, and its hint names the push to the target.
	dsts := []string{cur.branch}
	if from := r.last("branch." + cur.branch + ".remote"); from == "" || from == r.remote {
		dsts = append(dsts, r.upstreams(cur.branch)...)
	}
	return r.reach(dsts...)
}
