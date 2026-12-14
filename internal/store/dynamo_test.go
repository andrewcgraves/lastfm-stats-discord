package store

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// fakeDynamo speaks just enough of the DynamoDB JSON protocol for the store.
type fakeDynamo struct {
	mu    sync.Mutex
	puts  []map[string]any
	scans []map[string]any
}

func (f *fakeDynamo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")

	f.mu.Lock()
	defer f.mu.Unlock()
	switch target := r.Header.Get("X-Amz-Target"); target {
	case "DynamoDB_20120810.PutItem":
		f.puts = append(f.puts, req)
		io.WriteString(w, `{}`)
	case "DynamoDB_20120810.Scan":
		f.scans = append(f.scans, req)
		if _, ok := req["ExclusiveStartKey"]; !ok {
			io.WriteString(w, `{"Items":[
				{"discordID":{"N":"123456789012345678"},"lastFMName":{"S":"alice"}},
				{"discordID":{"N":"2"},"lastFMName":{"S":"  "}},
				{"discordID":{"N":"4"},"listenBrainzName":{"S":"carol"}}
			],"LastEvaluatedKey":{"discordID":{"N":"4"}}}`)
			return
		}
		io.WriteString(w, `{"Items":[
			{"discordID":{"N":"3"},"lastFMName":{"S":" bob "}},
			{"discordID":{"N":"5"},"lastFMName":{"S":"dave"},"listenBrainzName":{"S":"dave-lb"}},
			{"discordID":{"N":"6"}}
		]}`)
	default:
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"__type":"UnknownOperationException","message":"`+target+`"}`)
	}
}

func newTestStore(t *testing.T) (*Dynamo, *fakeDynamo) {
	t.Helper()
	fake := &fakeDynamo{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	cfg := aws.Config{
		Region:      "us-west-2",
		Credentials: credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
	}
	return newDynamo(cfg, "links", func(o *dynamodb.Options) { o.BaseEndpoint = aws.String(srv.URL) }), fake
}

func TestUsersReadsEveryPage(t *testing.T) {
	d, fake := newTestStore(t)
	users, err := d.Users(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []User{
		{DiscordID: 123456789012345678, Service: listens.LastFM, Name: "alice"},
		{DiscordID: 4, Service: listens.ListenBrainz, Name: "carol"},
		{DiscordID: 3, Service: listens.LastFM, Name: "bob"},
		{DiscordID: 5, Service: listens.LastFM, Name: "dave"}, // both set: Last.fm wins
	}
	if !slices.Equal(users, want) {
		t.Fatalf("got %+v\nwant %+v (blank and missing names skipped, whitespace trimmed)", users, want)
	}
	if len(fake.scans) != 2 {
		t.Fatalf("expected 2 scan pages, got %d", len(fake.scans))
	}
}

func TestLinkUserWritesOneServiceAttribute(t *testing.T) {
	tests := []struct {
		user      User
		want, not string
	}{
		{User{DiscordID: 123456789012345678, Service: listens.LastFM, Name: "alice"}, `"lastFMName":{"S":"alice"}`, "listenBrainzName"},
		{User{DiscordID: 123456789012345678, Service: listens.ListenBrainz, Name: "alice"}, `"listenBrainzName":{"S":"alice"}`, "lastFMName"},
	}
	for _, tc := range tests {
		t.Run(string(tc.user.Service), func(t *testing.T) {
			d, fake := newTestStore(t)
			if err := d.LinkUser(context.Background(), tc.user); err != nil {
				t.Fatal(err)
			}
			if len(fake.puts) != 1 {
				t.Fatalf("got %d puts", len(fake.puts))
			}
			b, _ := json.Marshal(fake.puts[0])
			got := string(b)
			for _, want := range []string{`"TableName":"links"`, `"discordID":{"N":"123456789012345678"}`, tc.want} {
				if !strings.Contains(got, want) {
					t.Errorf("PutItem request %s is missing %s", got, want)
				}
			}
			if strings.Contains(got, tc.not) {
				t.Errorf("PutItem request %s should not carry %s", got, tc.not)
			}
		})
	}
}

func TestLinkUserRejectsUnknownService(t *testing.T) {
	d, fake := newTestStore(t)
	if err := d.LinkUser(context.Background(), User{DiscordID: 1, Service: "myspace", Name: "x"}); err == nil {
		t.Fatal("expected an error")
	}
	if len(fake.puts) != 0 {
		t.Fatalf("nothing should be written, got %d puts", len(fake.puts))
	}
}

func TestPing(t *testing.T) {
	d, fake := newTestStore(t)
	if err := d.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.scans) != 1 || fake.scans[0]["Limit"] != float64(1) {
		t.Fatalf("ping should be a single 1-item scan, got %+v", fake.scans)
	}
}
