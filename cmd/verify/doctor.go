package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

func (s *stack) doctorCommand(ctx context.Context, out io.Writer) error {
	return s.command("doctor", out, func(p *proof) error { return s.doctor(ctx, p) })
}

// doctor changes nothing. It checks that the run is ours, the right build,
// healthy, and sealed off from the internet.
func (s *stack) doctor(ctx context.Context, p *proof) error {
	c, err := s.bot(ctx)
	if err != nil {
		return err
	}
	return errors.Join(s.checkOurs(ctx, p, c), s.checkBuild(ctx, p, c), s.checkHealthy(ctx, p), s.checkSealed(ctx, p, c))
}

func (s *stack) checkOurs(ctx context.Context, p *proof, c container) error {
	from, err := s.docker(ctx, "inspect", "-f", `{{index .Config.Labels "com.docker.compose.project.working_dir"}}`, c.ID)
	if err != nil {
		return err
	}
	return errors.Join(
		p.check(from == s.root, "the bot to have been started from "+s.root, from),
		p.check(c.Status == "running", "the bot to be running", c.Status),
	)
}

var loggedVersion = regexp.MustCompile(`starting lastfm-stats-discord" version=(\S+)`)

// version is what the running bot logged at startup.
func (s *stack) version(ctx context.Context, c container) (string, error) {
	log, err := s.docker(ctx, "logs", c.ID)
	if err != nil {
		return "", err
	}
	m := loggedVersion.FindStringSubmatch(log)
	if m == nil {
		return "", errors.New("the bot's log does not say which version it is")
	}
	return m[1], nil
}

func (s *stack) checkBuild(ctx context.Context, p *proof, c container) error {
	version, err := s.version(ctx, c)
	if err != nil {
		return err
	}
	image := p.check(c.Image == s.rec.BotImageID, "the bot to run image "+s.rec.BotImage, c.Image)
	if s.rec.Source == "" {
		p.logf("       the image was given with -image; it is version %s", version)
		return image
	}
	_, source, err := s.workingTree(ctx)
	if err != nil {
		return err
	}
	return errors.Join(image,
		p.check(version == s.rec.Version, "version "+s.rec.Version, version),
		p.check(source == s.rec.Source, "the code to be unchanged since launch", "newer code in the working tree. Run launch again"),
	)
}

func (s *stack) checkHealthy(ctx context.Context, p *proof) error {
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	st, err := w.State(ctx)
	if err != nil {
		return err
	}
	h, err := w.BotHealth(ctx)
	if err != nil {
		return err
	}
	var violations []string
	for _, v := range st.Violations {
		violations = append(violations, v.Where+": "+v.Detail)
	}
	return errors.Join(
		p.check(st.BotOnline, "a gateway connection", "none"),
		p.check(h.Status == 200, "GET /healthz to answer 200", fmt.Sprintf("%d %s", h.Status, h.Body)),
		p.check(len(st.GuildCommands) > 0, "slash commands in the server", "none"),
		p.check(len(violations) == 0, "nothing sent that Discord would refuse", strings.Join(violations, "; ")),
	)
}

// checkSealed proves that the bot cannot reach the real Discord: its only
// network is internal, it has no default route, and a connection to a public
// address fails while one to the world succeeds.
func (s *stack) checkSealed(ctx context.Context, p *proof, c container) error {
	networks, err := s.docker(ctx, "inspect", "-f", `{{range $name, $_ := .NetworkSettings.Networks}}{{$name}} {{end}}`, c.ID)
	if err != nil {
		return err
	}
	errs := []error{p.check(networks == s.project+"_sealed", "the bot to be on the sealed network only", networks)}
	internal, err := s.docker(ctx, "network", "inspect", "-f", "{{.Internal}}", s.project+"_sealed")
	if err != nil {
		return err
	}
	errs = append(errs, p.check(internal == "true", "that network to be internal", "internal="+internal))

	routes, err := s.inBot(ctx, "sh", "-c", "ip route && ip -6 route")
	if err != nil {
		return err
	}
	errs = append(errs, p.check(routes.code == 0 && !strings.Contains(routes.stdout, "default"), "no default route in the bot", routes.stdout+routes.stderr))

	world, err := s.inBot(ctx, "nc", "-z", "-w", "2", "world", "3128")
	if err != nil {
		return err
	}
	public, err := s.inBot(ctx, "nc", "-z", "-w", "2", "1.1.1.1", "443")
	if err != nil {
		return err
	}
	return errors.Join(append(errs,
		p.check(world.code == 0, "the bot to reach the fake world", fmt.Sprintf("nc exit status %d %s", world.code, world.stderr)),
		p.check(public.code == 1, "the bot not to reach 1.1.1.1:443", fmt.Sprintf("nc exit status %d %s", public.code, public.stderr)),
	)...)
}
