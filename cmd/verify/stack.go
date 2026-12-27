package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/fakeworld"
)

const (
	defaultSchedule = "30 12 * * 6"
	oneOffLabel     = "lastfm-verify.project"
)

// stack is one run: a Compose project of its own, and a folder of evidence.
type stack struct {
	root    string // the repo
	dir     string // .verify/<run>
	project string
	rec     record
	world   *fakeworld.Client
}

// record is what launch started, kept in run.json for the later commands.
type record struct {
	BotImage   string `json:"bot_image"`
	WorldImage string `json:"world_image"`
	BotImageID string `json:"bot_image_id"`
	// Version and Source describe the working tree the image was built from.
	// They are empty for an image that was given with -image.
	Version string `json:"version,omitempty"`
	Source  string `json:"source,omitempty"`
}

var runName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

func newStack(ctx context.Context, name string) (*stack, error) {
	if !runName.MatchString(name) {
		return nil, fmt.Errorf("%w: run name %q must be lowercase letters, digits and dashes", errUsage, name)
	}
	root, err := output(ctx, "", nil, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	// Two checkouts can use the same run name, so the project includes the path.
	sum := sha256.Sum256([]byte(root))
	s := &stack{root: root, dir: filepath.Join(root, ".verify", name), project: "lastfm-verify-" + name + "-" + hex.EncodeToString(sum[:3])}
	s.rec = record{BotImage: s.ownBotImage(), WorldImage: s.ownWorldImage()}
	raw, err := os.ReadFile(s.path("run.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &s.rec)
	}
	return s, err
}

func (s *stack) ownBotImage() string   { return s.project + "-bot" }
func (s *stack) ownWorldImage() string { return s.project + "-world" }

func (s *stack) path(name string) string { return filepath.Join(s.dir, name) }

// rel shortens a path for people who stand in the repo.
func (s *stack) rel(path string) string {
	if r, err := filepath.Rel(s.root, path); err == nil {
		return r
	}
	return path
}

// result is a finished command.
type result struct {
	stdout, stderr string
	code           int
}

// execute runs a command and returns its output, whatever its exit code.
func execute(ctx context.Context, dir string, env []string, name string, args ...string) (result, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	r := result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		err = nil
	}
	return r, err
}

// output runs a command that must succeed and returns its trimmed output.
func output(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	r, err := execute(ctx, dir, env, name, args...)
	if err == nil && r.code != 0 {
		err = fmt.Errorf("exit status %d", r.code)
	}
	if err != nil {
		return "", fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, tail(r.stderr, 30))
	}
	return strings.TrimSpace(r.stdout), nil
}

func tail(s string, lines int) string {
	all := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(all[max(0, len(all)-lines):], "\n")
}

func (s *stack) docker(ctx context.Context, args ...string) (string, error) {
	return output(ctx, s.root, nil, "docker", args...)
}

func (s *stack) composeArgs(args []string) []string {
	// --env-file keeps Compose away from the .env of a real bot.
	return append([]string{"compose", "-p", s.project, "-f", filepath.Join(s.root, "compose.verify.yaml"), "--env-file", os.DevNull}, args...)
}

func (s *stack) composeEnv(schedule string) []string {
	return []string{
		"VERIFY_BOT_IMAGE=" + s.rec.BotImage,
		"VERIFY_WORLD_IMAGE=" + s.rec.WorldImage,
		"VERIFY_CA_DIR=" + s.path("ca"),
		"VERIFY_DIGEST_SCHEDULE=" + schedule,
	}
}

func (s *stack) compose(ctx context.Context, args ...string) (string, error) {
	return output(ctx, s.root, s.composeEnv(defaultSchedule), "docker", s.composeArgs(args)...)
}

// inBot runs a command inside the running bot container.
func (s *stack) inBot(ctx context.Context, args ...string) (result, error) {
	return execute(ctx, s.root, s.composeEnv(defaultSchedule), "docker", s.composeArgs(append([]string{"exec", "-T", "bot"}, args...))...)
}

// exists reports whether the run has containers, running or not.
func (s *stack) exists(ctx context.Context) (bool, error) {
	ids, err := s.docker(ctx, "ps", "-aq", "--filter", "label=com.docker.compose.project="+s.project)
	return ids != "", err
}

// prepare empties the evidence folder and makes the images. A nil from means
// build them (the bot's only when image is empty); otherwise reuse from's.
func (s *stack) prepare(ctx context.Context, image string, from *stack) error {
	if err := os.RemoveAll(s.dir); err != nil {
		return err
	}
	authority, err := fakeworld.NewAuthority()
	if err != nil {
		return err
	}
	if err := authority.Save(s.path("ca")); err != nil {
		return err
	}
	if from != nil {
		s.rec = from.rec
		return s.save()
	}

	s.rec = record{BotImage: cmp.Or(image, s.ownBotImage()), WorldImage: s.ownWorldImage()}
	err = together(
		func() error {
			_, err := s.compose(ctx, "build", "--quiet", "world")
			return err
		},
		func() error {
			if image != "" {
				return nil
			}
			return s.buildBot(ctx)
		},
	)
	if err != nil {
		return err
	}
	if s.rec.BotImageID, err = s.docker(ctx, "image", "inspect", "-f", "{{.Id}}", s.rec.BotImage); err != nil {
		return err
	}
	return s.save()
}

func (s *stack) save() error {
	raw, err := json.MarshalIndent(s.rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path("run.json"), raw, 0o644)
}

// buildBot builds the production Dockerfile from the working tree.
func (s *stack) buildBot(ctx context.Context) error {
	var err error
	if s.rec.Version, s.rec.Source, err = s.workingTree(ctx); err != nil {
		return err
	}
	_, err = s.docker(ctx, "build", "--quiet", "--load", "--build-arg", "VERSION="+s.rec.Version, "-t", s.rec.BotImage, ".")
	return err
}

// workingTree returns the version to stamp on a build, and a hash of the files
// that decide what the bot does.
func (s *stack) workingTree(ctx context.Context) (version, source string, err error) {
	git := func(args ...string) (string, error) { return output(ctx, s.root, nil, "git", args...) }
	if version, err = git("rev-parse", "--short", "HEAD"); err != nil {
		return "", "", err
	}
	status, err := git("status", "--porcelain")
	if err != nil {
		return "", "", err
	}
	if status != "" {
		version += "-dirty"
	}
	files, err := git("ls-files", "-co", "--exclude-standard", "--", "*.go", "go.mod", "go.sum", "Dockerfile",
		":!*_test.go", ":!cmd/verify", ":!internal/fakeworld")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	for f := range strings.Lines(files) {
		f = strings.TrimSpace(f)
		data, err := os.ReadFile(filepath.Join(s.root, f))
		if err != nil && !errors.Is(err, os.ErrNotExist) { // a deleted file is still listed
			return "", "", err
		}
		h.Write(fmt.Appendf(nil, "%s %d\n", f, len(data)))
		h.Write(data)
	}
	return version, hex.EncodeToString(h.Sum(nil)), nil
}

// up starts everything and waits until a member could use the bot.
func (s *stack) up(ctx context.Context) error {
	if _, err := s.compose(ctx, "up", "-d"); err != nil {
		return err
	}
	return s.ready(ctx)
}

// client connects to the world's control API.
func (s *stack) client(ctx context.Context) (*fakeworld.Client, error) {
	if s.world == nil {
		addr, err := s.compose(ctx, "port", "world", "8081")
		if err != nil {
			return nil, fmt.Errorf("the run is not up; start it with launch: %w", err)
		}
		s.world = fakeworld.NewClient(addr)
	}
	return s.world, nil
}

// ready waits until the gateway is connected, the server has the commands, and
// the health endpoint says so.
func (s *stack) ready(ctx context.Context) error {
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	missing := ""
	err = s.poll(ctx, time.Minute, func() (bool, error) {
		st, err := w.State(ctx)
		if err != nil {
			missing = err.Error()
			return false, nil //nolint:nilerr // not up yet, so ask again
		}
		h, err := w.BotHealth(ctx)
		switch {
		case !st.BotOnline:
			missing = "no gateway connection"
		case len(st.GuildCommands) == 0:
			missing = "no commands registered in the server"
		case err != nil:
			missing = "no health endpoint: " + err.Error()
		case h.Status != 200:
			missing = fmt.Sprintf("health is %d %s", h.Status, h.Body)
		default:
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		_ = s.saveLogs(ctx) // the first error matters more
		return fmt.Errorf("the bot did not become ready: %w (%s). Its log is in %s", err, missing, s.rel(s.path("logs")))
	}
	return nil
}

var errTimeout = errors.New("timed out")

// poll calls done until it is true. It gives up at once if the bot has exited.
func (s *stack) poll(ctx context.Context, limit time.Duration, done func() (bool, error)) error {
	deadline := time.Now().Add(limit)
	for i := 1; ; i++ {
		ok, err := done()
		if ok || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w after %s", errTimeout, limit)
		}
		if i%10 == 0 {
			if c, err := s.bot(ctx); err == nil && c.Status == "exited" {
				return fmt.Errorf("the bot exited with status %d", c.ExitCode)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// container is what Docker knows about the bot's container.
type container struct {
	ID, Status, StartedAt, Image string
	ExitCode                     int
}

func (s *stack) bot(ctx context.Context) (container, error) {
	var c container
	id, err := s.compose(ctx, "ps", "-aq", "bot")
	if err != nil {
		return c, err
	}
	if id == "" {
		return c, errors.New("the bot has no container; start the run with launch")
	}
	raw, err := s.docker(ctx, "inspect", "-f",
		`{"ID":"{{.Id}}","Status":"{{.State.Status}}","StartedAt":"{{.State.StartedAt}}","Image":"{{.Image}}","ExitCode":{{.State.ExitCode}}}`, id)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(raw), &c)
}

// saveLogs writes the log of each current container to logs/. A new bot
// container gets a new file, so a restart loses nothing.
func (s *stack) saveLogs(ctx context.Context) error {
	if err := os.MkdirAll(s.path("logs"), 0o755); err != nil {
		return err
	}
	list, err := s.docker(ctx, "ps", "-a", "--no-trunc", "--filter", "label=com.docker.compose.project="+s.project,
		"--format", `{{.ID}} {{.Label "com.docker.compose.service"}}`)
	if err != nil {
		return err
	}
	for line := range strings.Lines(list) {
		id, service, _ := strings.Cut(strings.TrimSpace(line), " ")
		r, err := execute(ctx, s.root, nil, "docker", "logs", id)
		if err != nil {
			return err
		}
		if err := os.WriteFile(s.path(filepath.Join("logs", service+"-"+id[:12]+".log")), []byte(r.stdout+r.stderr), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// restartBot replaces the bot's container with one on another schedule. The
// old one is killed, so that a digest it has just begun cannot finish or
// apologize in the channel.
func (s *stack) restartBot(ctx context.Context, schedule string) error {
	if _, err := s.compose(ctx, "kill", "bot"); err != nil {
		return err
	}
	if err := s.saveLogs(ctx); err != nil {
		return err
	}
	_, err := output(ctx, s.root, s.composeEnv(schedule), "docker", s.composeArgs([]string{"up", "-d", "--no-deps", "bot"})...)
	return err
}

// collect saves the final state of the world and the logs.
func (s *stack) collect(ctx context.Context) error {
	errs := []error{s.saveLogs(ctx)}
	w, err := s.client(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	st, err := w.State(ctx)
	errs = append(errs, err)
	msgs, err := w.Messages(ctx)
	errs = append(errs, err)
	for name, v := range map[string]any{"world.json": st, "messages.json": msgs} {
		raw, err := json.MarshalIndent(v, "", "  ")
		if err == nil {
			err = os.WriteFile(s.path(name), raw, 0o644)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// down removes the run's containers, networks and volumes.
func (s *stack) down(ctx context.Context) error {
	if _, err := s.compose(ctx, "down", "--volumes", "--remove-orphans", "--timeout", "5"); err != nil {
		return err
	}
	ids, err := s.docker(ctx, "ps", "-aq", "--filter", "label="+oneOffLabel+"="+s.project)
	if err != nil || ids == "" {
		return err
	}
	_, err = s.docker(ctx, append([]string{"rm", "-f"}, strings.Fields(ids)...)...)
	return err
}

// forget removes what outlives the containers: the images this run built and
// its certificate authority. Then it proves that nothing is left.
func (s *stack) forget(ctx context.Context) error {
	if err := os.RemoveAll(s.path("ca")); err != nil {
		return err
	}
	for _, image := range []string{s.ownBotImage(), s.ownWorldImage()} {
		if id, err := s.docker(ctx, "image", "ls", "-q", image); err != nil {
			return err
		} else if id == "" {
			continue
		}
		if _, err := s.docker(ctx, "image", "rm", image); err != nil {
			return err
		}
	}
	label := "label=com.docker.compose.project=" + s.project
	for what, args := range map[string][]string{
		"containers": {"ps", "-aq", "--filter", label},
		"networks":   {"network", "ls", "-q", "--filter", label},
		"volumes":    {"volume", "ls", "-q", "--filter", label},
	} {
		if left, err := s.docker(ctx, args...); err != nil {
			return err
		} else if left != "" {
			return fmt.Errorf("%s of project %s remain: %s", what, s.project, strings.Join(strings.Fields(left), " "))
		}
	}
	return nil
}

// together runs fns at the same time and returns all of their errors.
func together(fns ...func() error) error {
	errs := make([]error, len(fns))
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Go(func() { errs[i] = fn() })
	}
	wg.Wait()
	return errors.Join(errs...)
}
