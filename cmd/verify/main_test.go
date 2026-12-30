package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"slices"
	"testing"
)

func TestBadUsageIsReportedBeforeDockerIsTouched(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"nope"},
		{"launch", "extra"},
		{"launch", "-run", "Not A Name"},
		{"launch", "-nope"},
		{"doctor", "-image", "x"},
		{"slash", "1001"},
		{"slash", "1001", "ping", "no-equals-sign"},
		{"delete-channel"},
		{"fault", "gateway"},
		{"fault", "gateway", "maybe"},
	} {
		if err := run(context.Background(), args, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("run(%q) = %v, want bad usage", args, err)
		}
	}
}

func TestFlagsMayFollowArguments(t *testing.T) {
	fs := flag.NewFlagSet("slash", flag.ContinueOnError)
	name := fs.String("run", "local", "")
	rest, err := parseMixed(fs, []string{"1001", "-run", "x", "link-lastfm", "lastfm-username=a=b"})
	if err != nil || *name != "x" || !slices.Equal(rest, []string{"1001", "link-lastfm", "lastfm-username=a=b"}) {
		t.Errorf("rest = %q, run = %q, err = %v", rest, *name, err)
	}
}
