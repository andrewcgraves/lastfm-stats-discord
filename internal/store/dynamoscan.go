package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
)

// dynamoScan is the JSON printed by `aws dynamodb scan --output json` for the
// table earlier versions used: discordID plus a lastFMName or
// listenBrainzName.
type dynamoScan struct {
	Items *[]struct {
		DiscordID        struct{ N string } `json:"discordID"`
		LastFMName       struct{ S string } `json:"lastFMName"`
		ListenBrainzName struct{ S string } `json:"listenBrainzName"`
	} `json:"Items"`
}

// ParseDynamoScan reads the links from a DynamoDB scan of the old links table.
// Last.fm wins if an item has both names. Items with no name are not links:
// they are counted in skipped.
func ParseDynamoScan(r io.Reader) (users []User, skipped int, err error) {
	var scan dynamoScan
	if err := json.NewDecoder(r).Decode(&scan); err != nil {
		return nil, 0, fmt.Errorf("reading scan JSON: %w", err)
	}
	if scan.Items == nil {
		return nil, 0, errors.New(`no "Items": expected the output of aws dynamodb scan --output json`)
	}
	for i, item := range *scan.Items {
		id, err := strconv.ParseInt(item.DiscordID.N, 10, 64)
		if err != nil {
			return nil, 0, fmt.Errorf("item %d: discordID %q is not a number", i, item.DiscordID.N)
		}
		account, err := listens.NewAccount(listens.LastFM, strings.TrimSpace(item.LastFMName.S))
		if err != nil {
			account, err = listens.NewAccount(listens.ListenBrainz, strings.TrimSpace(item.ListenBrainzName.S))
		}
		if err != nil {
			skipped++
			continue
		}
		users = append(users, User{DiscordID: id, Account: account})
	}
	return users, skipped, nil
}
