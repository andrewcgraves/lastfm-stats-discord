package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/fakeworld"
)

// The accounts below are described in internal/fakeworld/listening.go.

// Members of the server. The failing one sorts between the others, so a
// failure that stops the digest hides somebody.
const (
	memberBusyLB  = "1001"
	memberFailing = "1002"
	memberBusyFM  = "1003"
	memberQuiet   = "1004"
	memberRelinks = "2001"
	memberUnknown = "2002"
)

const (
	linkLB = "link-listenbrainz"
	linkFM = "link-lastfm"
	optLB  = "listenbrainz-username"
	optFM  = "lastfm-username"
)

// configJourney runs the image on its own, with settings that are missing or
// wrong. The operator must see every problem in one go.
func (s *stack) configJourney(ctx context.Context, p *proof) error {
	good := []string{"DISCORD_TOKEN=x", "CHANNEL_ID=1", "DATABASE_URL=postgres://nowhere/x"}
	bad := []string{
		"DIGEST_SCHEDULE=whenever", "DIGEST_TIMEZONE=Mars/Olympus", "DIGEST_ACTIVITY_GRAPH=maybe", "HEALTH_PORT=http",
		"WATCHDOG_RECONNECT_AFTER=soon", "WATCHDOG_EXIT_AFTER=-1m", "LOG_LEVEL=loud", "SPOTIFY_ID=x",
	}
	var badNames []string
	for _, kv := range bad {
		name, _, _ := strings.Cut(kv, "=")
		badNames = append(badNames, name)
	}
	return together(
		func() error {
			return s.runImage(ctx, p, "no settings", nil, nil, 2, []string{"DISCORD_TOKEN", "CHANNEL_ID", "DATABASE_URL"})
		},
		func() error {
			return s.runImage(ctx, p, "invalid settings", append(good, bad...), nil, 2, badNames)
		},
		func() error {
			return s.runImage(ctx, p, "healthcheck with no bot running", nil, []string{"healthcheck"}, 1, nil)
		},
	)
}

// runImage runs the bot's image once and checks its exit code, and that its
// error output mentions every one of names.
func (s *stack) runImage(ctx context.Context, p *proof, what string, env, args []string, code int, names []string) error {
	cmd := []string{"run", "--rm", "--network", "none", "--label", oneOffLabel + "=" + s.project}
	for _, kv := range env {
		cmd = append(cmd, "-e", kv)
	}
	r, err := execute(ctx, s.root, nil, "docker", append(append(cmd, s.rec.BotImage), args...)...)
	if err != nil {
		return err
	}
	p.logf("%s: docker %s\nexit status %d\n%s%s", what, strings.Join(append(cmd[:len(cmd):len(cmd)], args...), " "), r.code, r.stdout, r.stderr)
	errs := []error{p.check(r.code == code, fmt.Sprintf("%s to exit with status %d", what, code), fmt.Sprint(r.code))}
	for _, n := range names {
		errs = append(errs, p.check(strings.Contains(r.stderr, n), what+" to be reported with "+n, r.stderr))
	}
	return errors.Join(errs...)
}

func (s *stack) commandsJourney(ctx context.Context, p *proof) error {
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	c, err := s.bot(ctx)
	if err != nil {
		return err
	}
	version, err := s.version(ctx, c)
	if err != nil {
		return err
	}
	if len(version) == 40 { // a full commit hash is shown the way git shortens it
		version = version[:7]
	}
	var st fakeworld.Snapshot
	err = s.poll(ctx, 10*time.Second, func() (bool, error) {
		st, err = w.State(ctx)
		return st.GlobalOverwrite && strings.Contains(st.AboutMe, version), err
	})
	if err != nil && !errors.Is(err, errTimeout) { // on a timeout, the checks say what is missing
		return err
	}
	var names []string
	for _, c := range st.GuildCommands {
		names = append(names, "/"+c.Name)
	}
	slices.Sort(names)
	want := []string{"/channels", "/" + linkFM, "/" + linkLB, "/manual-trigger", "/ping"}
	err = errors.Join(
		p.check(slices.Equal(names, want), "the server to have "+strings.Join(want, ", "), strings.Join(names, ", ")),
		p.check(st.GlobalOverwrite && len(st.GlobalCommands) == 0, "the global commands to be cleared", fmt.Sprintf("cleared=%v, %d left", st.GlobalOverwrite, len(st.GlobalCommands))),
		p.check(strings.Contains(st.Presence, "Listening to"), "a Listening status", st.Presence),
		p.check(strings.HasPrefix(st.AboutMe, "Posts what everyone listened to.") && strings.HasSuffix(st.AboutMe, "Version: "+version),
			"About Me to keep the owner's text and end with Version: "+version, st.AboutMe),
	)

	it, slashErr := s.slash(ctx, p, memberBusyLB, "ping", nil)
	if slashErr == nil {
		slashErr = p.check(strings.Contains(it.text(), "round trip"), "/ping to reply with the round trip time", it.text())
	}
	return errors.Join(err, slashErr, s.checkHealthcheck(ctx, p, 0))
}

// checkHealthcheck runs the command that Docker's HEALTHCHECK runs.
func (s *stack) checkHealthcheck(ctx context.Context, p *proof, code int) error {
	r, err := s.inBot(ctx, "/discord-bot", "healthcheck")
	if err != nil {
		return err
	}
	return p.check(r.code == code, fmt.Sprintf("healthcheck to exit with status %d", code), fmt.Sprintf("%d %s", r.code, r.stderr))
}

// link uses a link command and checks that the bot confirmed it.
func (s *stack) link(ctx context.Context, p *proof, member, command, option, name string) error {
	it, err := s.slash(ctx, p, member, command, map[string]string{option: name})
	if err != nil {
		return err
	}
	return p.check(strings.Contains(it.text(), ":link:") && strings.Contains(it.text(), "<@"+member+">"),
		fmt.Sprintf("/%s to confirm the link of <@%s>", command, member), it.text())
}

func (s *stack) linkJourney(ctx context.Context, p *proof) error {
	unknown := func(command, option string) error {
		it, err := s.slash(ctx, p, memberUnknown, command, map[string]string{option: "nobody_at_all"})
		if err != nil {
			return err
		}
		return p.check(strings.Contains(it.text(), "couldn't find"), "/"+command+" to say that it can't find nobody_at_all", it.text())
	}
	row := func(member, want string) error {
		links, err := s.links(ctx, p)
		if err != nil {
			return err
		}
		return p.check(links[member] == want, fmt.Sprintf("the row of %s to be %q", member, want), fmt.Sprintf("%q", links[member]))
	}
	return errors.Join(
		together(
			func() error { return s.link(ctx, p, memberRelinks, linkLB, optLB, "quiet_quinn") },
			func() error { return unknown(linkLB, optLB) },
			func() error { return unknown(linkFM, optFM) },
		),
		row(memberRelinks, "listenbrainz quiet_quinn"),
		row(memberUnknown, ""),
		// Linking again replaces the link, and stores Last.fm's own spelling.
		s.link(ctx, p, memberRelinks, linkFM, optFM, "quietkim"),
		row(memberRelinks, "lastfm QuietKim"),
	)
}

// linkMembers links the members that checkDigest looks for.
func (s *stack) linkMembers(ctx context.Context, p *proof) error {
	return together(
		func() error { return s.link(ctx, p, memberBusyLB, linkLB, optLB, "busy_bea") },
		func() error { return s.link(ctx, p, memberFailing, linkLB, optLB, "failing_fay") },
		func() error { return s.link(ctx, p, memberBusyFM, linkFM, optFM, "BusyBob") },
		func() error { return s.link(ctx, p, memberQuiet, linkFM, optFM, "QuietKim") },
	)
}

func (s *stack) manualDigestJourney(ctx context.Context, p *proof) error {
	if err := s.linkMembers(ctx, p); err != nil {
		return err
	}
	it, err := s.slash(ctx, p, memberBusyLB, "manual-trigger", nil)
	if err != nil {
		return err
	}
	return s.checkDigest(ctx, p, it.Messages)
}

func (s *stack) scheduledDigestJourney(ctx context.Context, p *proof) error {
	if err := s.linkMembers(ctx, p); err != nil {
		return err
	}
	posted, err := s.digest(ctx, p)
	if err != nil {
		return err
	}
	return s.checkDigest(ctx, p, posted)
}

// channelsJourney moves the weekly digest to another channel, then deletes that
// channel. A digest must never be lost on the way.
func (s *stack) channelsJourney(ctx context.Context, p *proof) error {
	if err := s.link(ctx, p, memberBusyLB, linkLB, optLB, "busy_bea"); err != nil {
		return err
	}
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	st, err := w.State(ctx)
	if err != nil {
		return err
	}
	mention := map[string]string{} // by channel name
	for _, c := range st.Channels {
		mention[c.Name] = "<#" + c.ID + ">"
	}
	says := func(command string, options map[string]string, texts ...string) error {
		it, err := s.slash(ctx, p, fakeworld.ManagerID, command, options)
		if err != nil {
			return err
		}
		errs := []error{p.check(!slices.ContainsFunc(it.Messages, func(m fakeworld.Message) bool { return !m.Ephemeral }),
			"only the member who asked to see the reply", show(it.Messages))}
		for _, t := range texts {
			errs = append(errs, p.check(strings.Contains(it.text(), t), fmt.Sprintf("/%s to say %q", command, t), it.text()))
		}
		return errors.Join(errs...)
	}
	move := func(channel string) map[string]string {
		return map[string]string{"messages": "Weekly listening digest", "channel": channel}
	}
	// digestIn checks that the scheduled digest went to channel and nowhere else.
	digestIn := func(channel string) ([]fakeworld.Message, error) {
		posted, err := s.digest(ctx, p)
		if err != nil {
			return nil, err
		}
		elsewhere := slices.ContainsFunc(posted, func(m fakeworld.Message) bool { return m.Channel != channel })
		section := slices.ContainsFunc(posted, func(m fakeworld.Message) bool {
			return slices.ContainsFunc(m.Embeds, func(e fakeworld.Embed) bool { return strings.Contains(e.Description, "<@"+memberBusyLB+">") })
		})
		return posted, errors.Join(
			p.check(!elsewhere, "every message to be in #"+channel, show(posted)),
			p.check(section, "the digest to have a section for member "+memberBusyLB, show(posted)),
		)
	}

	_, hidden := s.slash(ctx, p, memberBusyLB, "channels show", nil)
	errs := []error{
		p.check(hidden != nil && strings.Contains(hidden.Error(), "does not offer"), "/channels to be hidden from a member without Manage Server", fmt.Sprint(hidden)),
		says("channels show", nil, mention["music"], "(default)"),
		says("channels set", move("read-only"), "nothing was changed", "Send Messages, Embed Links, Attach Files"),
		says("channels show", nil, mention["music"], "(default)"),
		says("channels set", move("stats"), "now posted in "+mention["stats"]),
	}
	_, err = digestIn("stats")
	// The digest restarted the bot, so this also proves that the choice is kept.
	errs = append(errs, err, says("channels show", nil, mention["stats"]))

	if err := s.deleteChannel(ctx, p, "stats"); err != nil {
		return errors.Join(append(errs, err)...)
	}
	posted, err := digestIn("music")
	notice := slices.ContainsFunc(posted, func(m fakeworld.Message) bool { return strings.Contains(m.Content, "can't post in "+mention["stats"]) })
	return errors.Join(append(errs, err, p.check(notice, "a note that the chosen channel is gone", show(posted)))...)
}

// checkDigest checks what the members linked by linkMembers get to
// see. It leaves the wording and layout to the golden files.
func (s *stack) checkDigest(ctx context.Context, p *proof, msgs []fakeworld.Message) error {
	var embeds []fakeworld.Embed
	for _, m := range msgs {
		embeds = append(embeds, m.Embeds...)
	}
	section := func(member string) (string, error) {
		i := slices.IndexFunc(embeds, func(e fakeworld.Embed) bool { return strings.Contains(e.Description, "<@"+member+">") })
		if i < 0 {
			return "", p.check(false, "a section for member "+member, show(msgs))
		}
		return embeds[i].Title + "\n" + embeds[i].Description, nil
	}
	mentions := func(member, what string, texts ...string) error {
		got, err := section(member)
		if err != nil {
			return err
		}
		var errs []error
		for _, t := range texts {
			errs = append(errs, p.check(strings.Contains(got, t), fmt.Sprintf("member %s's section (%s) to contain %q", member, what, t), got))
		}
		return errors.Join(errs...)
	}
	busy := func(member string) error {
		got, err := section(member)
		if err != nil {
			return err
		}
		errs := []error{mentions(member, "a busy week", "9", "Plain Song")}
		// Every use of the plain word must be inside the escaped spelling.
		for word, escaped := range map[string]string{
			"NSYNC": `\*NSYNC`, "Backtick": "\\`Backtick\\`", "snake": `snake\_case \~ \[crew\]`,
		} {
			n := strings.Count(got, word)
			errs = append(errs, p.check(n > 0 && n == strings.Count(got, escaped),
				fmt.Sprintf("%s to always be escaped as %s in member %s's section", word, escaped, member), got))
		}
		for _, wrong := range []string{"Old Song", "Playing Now"} {
			errs = append(errs, p.check(!strings.Contains(got, wrong), fmt.Sprintf("%q not to count for member %s", wrong, member), got))
		}
		return errors.Join(errs...)
	}
	return errors.Join(
		busy(memberBusyLB),
		mentions(memberFailing, "a failed service", "Couldn't load"),
		busy(memberBusyFM),
		mentions(memberQuiet, "a quiet week", "listened to nothing"),
		s.checkChart(ctx, p, msgs),
	)
}

// checkChart decodes the chart, and checks that something is drawn on it.
func (s *stack) checkChart(ctx context.Context, p *proof, msgs []fakeworld.Message) error {
	if err := s.saveAttachments(ctx, p, msgs); err != nil {
		return err
	}
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		for _, a := range m.Attachments {
			if !slices.ContainsFunc(m.Embeds, func(e fakeworld.Embed) bool { return e.Image != nil && e.Image.URL == "attachment://"+a.Filename }) {
				continue
			}
			data, err := w.Attachment(ctx, a.ID)
			if err != nil {
				return err
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				return p.check(false, a.Filename+" to be a PNG", err.Error())
			}
			colors := map[color.Color]bool{}
			for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
				for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
					colors[img.At(x, y)] = true
				}
			}
			size := img.Bounds().Size()
			return p.check(size.X >= 200 && size.Y >= 100 && len(colors) > 2, "a chart with lines on it, at least 200 by 100",
				fmt.Sprintf("%d by %d in %d colors", size.X, size.Y, len(colors)))
		}
	}
	return p.check(false, "an embed that shows an attached chart", show(msgs))
}

// contractJourney fails if the bot did anything Discord or a listening service
// would have refused during the journeys before it.
func (s *stack) contractJourney(ctx context.Context, p *proof) error {
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	st, err := w.State(ctx)
	if err != nil {
		return err
	}
	p.logf("%d requests and connections, %d heartbeats", len(st.Traffic), st.Heartbeats)
	errs := []error{p.check(len(st.Traffic) > 0, "traffic to judge", "none")}
	for _, v := range st.Violations {
		errs = append(errs, p.check(false, "nothing that the real services would refuse", v.Where+": "+v.Detail))
	}
	return errors.Join(errs...)
}

// notRestarted checks that the bot is still the process it was in before.
func (s *stack) notRestarted(ctx context.Context, p *proof, before container) error {
	now, err := s.bot(ctx)
	if err != nil {
		return err
	}
	same := now.ID == before.ID && now.StartedAt == before.StartedAt && now.Status == "running"
	return p.check(same, "the same process as before the outage, started "+before.StartedAt, now.Status+", started "+now.StartedAt)
}

func (s *stack) gatewayOutageJourney(ctx context.Context, p *proof) error {
	before, err := s.bot(ctx)
	if err != nil {
		return err
	}
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	health := func(want int, limit time.Duration) error {
		start, got := time.Now(), fakeworld.Health{}
		err := s.poll(ctx, limit, func() (bool, error) {
			got, err = w.BotHealth(ctx)
			return got.Status == want, err
		})
		if err != nil && !errors.Is(err, errTimeout) {
			return err
		}
		p.logf("GET /healthz after %s: %d %s", time.Since(start).Round(100*time.Millisecond), got.Status, got.Body)
		return p.check(got.Status == want, fmt.Sprintf("health to become %d within %s", want, limit), fmt.Sprintf("%d %s", got.Status, got.Body))
	}

	if err := s.fault(ctx, p, string(fakeworld.FaultGateway), true); err != nil {
		return err
	}
	errs := []error{health(503, 10*time.Second), s.checkHealthcheck(ctx, p, 1)}
	if err := s.fault(ctx, p, string(fakeworld.FaultGateway), false); err != nil {
		return err
	}
	errs = append(errs, health(200, 30*time.Second))
	it, err := s.slash(ctx, p, memberBusyLB, "ping", nil)
	if err == nil {
		err = p.check(strings.Contains(it.text(), "Pong"), "/ping to work again", it.text())
	}
	return errors.Join(append(errs, err, s.notRestarted(ctx, p, before))...)
}

func (s *stack) databaseOutageJourney(ctx context.Context, p *proof) error {
	before, err := s.bot(ctx)
	if err != nil {
		return err
	}
	if err := s.link(ctx, p, memberBusyLB, linkFM, optFM, "BusyBob"); err != nil {
		return err
	}
	if err := s.fault(ctx, p, faultDatabase, true); err != nil {
		return err
	}
	apologizes := func(member, command string, options map[string]string) error {
		it, err := s.slash(ctx, p, member, command, options)
		if err != nil {
			return err
		}
		return p.check(strings.Contains(it.text(), "try again"), "/"+command+" to fail with a request to try again", it.text())
	}
	during := together(
		func() error { return apologizes(memberQuiet, linkFM, map[string]string{optFM: "QuietKim"}) },
		func() error { return apologizes(memberBusyLB, "manual-trigger", nil) },
	)
	if err := s.fault(ctx, p, faultDatabase, false); err != nil {
		return errors.Join(during, err)
	}
	after := s.link(ctx, p, memberQuiet, linkFM, optFM, "QuietKim")
	links, err := s.links(ctx, p)
	if err != nil {
		return errors.Join(during, after, err)
	}
	return errors.Join(during, after,
		p.check(links[memberBusyLB] == "lastfm BusyBob" && links[memberQuiet] == "lastfm QuietKim", "both links in the table", fmt.Sprint(links)),
		s.notRestarted(ctx, p, before),
	)
}

// shutdownJourney stops the bot for good, so it runs last in its stack.
func (s *stack) shutdownJourney(ctx context.Context, p *proof) error {
	start := time.Now()
	if _, err := s.compose(ctx, "kill", "-s", "SIGTERM", "bot"); err != nil {
		return err
	}
	const limit = 10 * time.Second // Docker kills a container that takes longer
	var c container
	var err error
	for {
		if c, err = s.bot(ctx); err != nil {
			return err
		}
		if c.Status == "exited" || time.Since(start) > limit {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	p.logf("%s after SIGTERM: %s, exit status %d", time.Since(start).Round(100*time.Millisecond), c.Status, c.ExitCode)
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	st, err := w.State(ctx)
	if err != nil {
		return err
	}
	return errors.Join(
		p.check(c.Status == "exited" && c.ExitCode == 0, "the bot to exit with status 0 within "+limit.String(), fmt.Sprintf("%s, exit status %d", c.Status, c.ExitCode)),
		p.check(!st.BotOnline, "the bot to leave the gateway", "still connected"),
	)
}
