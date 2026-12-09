package fakegithub_test

// Phase-two slice V6 review fix round 1 (J1): the collaborator permission
// API of the fake reports a human's permission, reports no permission for a
// bot account, and reports the permission AddAppCollaborator granted to an
// App's bot, which stays a Bot in every payload. The real
// github.APIClient.CanDecideWorkItem reads it, so a scenario can give a bot
// write permission and still expect its comments to be no human's.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func TestCollaboratorPermissionsOfHumansAndAppBots(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	writer := fixture.fake.AddUser("wendy", fakegithub.Write)
	reader := fixture.fake.AddUser("rob", fakegithub.Read)
	// GitHub reports a maintain collaborator's legacy permission as write
	// and an admin's as admin, both write or above (V5 actor policies).
	maintainer := fixture.fake.AddUser("mia", fakegithub.Maintain)
	admin := fixture.fake.AddUser("ada", fakegithub.Admin)
	for _, tc := range []struct {
		login string
		id    int64
		want  bool
	}{{writer.Login, writer.ID, true}, {reader.Login, reader.ID, false}, {maintainer.Login, maintainer.ID, true}, {admin.Login, admin.ID, true}} {
		got, err := fixture.client.CanDecideWorkItem(ctx, fixture.token, owner, repository, tc.login, tc.id)
		if err != nil || got != tc.want {
			t.Errorf("CanDecideWorkItem(%s) = (%t, %v), want %t", tc.login, got, err, tc.want)
		}
	}

	issue, err := fixture.fake.CreateIssue(writer, "Add a greeting", "Body.")
	fixture.must(err)
	fixture.must(fixture.fake.BotComment(developerApp, issue, "Before the grant."))
	fixture.deliver()
	botID := botCommentAuthor(t, fixture, 0)
	if got, err := fixture.client.CanDecideWorkItem(ctx, fixture.token, owner, repository, developerBot, botID); err != nil || got {
		t.Errorf("CanDecideWorkItem(%s) before the grant = (%t, %v), want no permission", developerBot, got, err)
	}

	if err := fixture.fake.AddAppCollaborator("no-such-app", fakegithub.Write); err == nil {
		t.Error("AddAppCollaborator() of an unknown App succeeded")
	}
	if err := fixture.fake.AddAppCollaborator(developerApp, fakegithub.Permission("owner")); err == nil {
		t.Error("AddAppCollaborator() with an unknown permission succeeded")
	}
	fixture.must(fixture.fake.AddAppCollaborator(developerApp, fakegithub.Write))
	if got, err := fixture.client.CanDecideWorkItem(ctx, fixture.token, owner, repository, developerBot, botID); err != nil || !got {
		t.Errorf("CanDecideWorkItem(%s) after a write grant = (%t, %v), want write permission", developerBot, got, err)
	}
	fixture.must(fixture.fake.BotComment(developerApp, issue, "After the grant."))
	fixture.deliver()
	if author := botCommentAuthor(t, fixture, 1); author != botID {
		t.Errorf("the bot's second comment author = %d, want the same bot %d", author, botID)
	}
}

// botCommentAuthor returns the author ID of the nth (from 0) created Issue
// comment the inbox holds, which must be the Developer App's bot, a Bot.
func botCommentAuthor(t *testing.T, fixture *fixture, nth int) int64 {
	t.Helper()
	seen := 0
	for _, delivery := range fixture.inbox.deliveries {
		if delivery.EventName != "issue_comment" || delivery.Action != "created" {
			continue
		}
		if seen < nth {
			seen++
			continue
		}
		var payload struct {
			Comment struct {
				User struct {
					ID    int64  `json:"id"`
					Login string `json:"login"`
					Type  string `json:"type"`
				} `json:"user"`
			} `json:"comment"`
		}
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Comment.User.Login != developerBot || payload.Comment.User.Type != "Bot" || payload.Comment.User.ID <= 0 {
			t.Fatalf("comment author = %+v, want the Bot %s", payload.Comment.User, developerBot)
		}
		return payload.Comment.User.ID
	}
	t.Fatalf("no Issue comment %d among the deliveries", nth)
	return 0
}
