package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/slack-go/slack"
)

// requireActiveRecipient deliberately reads Slack's live profile instead of the
// directory cache. Old messages and DM IDs can outlive the recipient's account.
// A failed lookup must never be treated as evidence that a recipient is active.
func (c *MCPSlackClient) requireActiveRecipient(ctx context.Context, userID string) error {
	if !slackUserIDPattern.MatchString(userID) {
		return fmt.Errorf("cannot verify Slack recipient %q: resolve an exact user ID first", userID)
	}
	user, err := c.GetUserInfoContext(ctx, userID)
	if err != nil {
		return fmt.Errorf("cannot verify active Slack recipient %s; nothing sent: %w", userID, err)
	}
	if user == nil || user.ID != userID {
		return fmt.Errorf("cannot verify active Slack recipient %s; nothing sent: profile missing or mismatched", userID)
	}
	if user.Deleted {
		return fmt.Errorf("Slack recipient %s is deactivated (deleted=true); nothing sent. Resolve the person's current active profile; historical messages or a successful DM open do not verify an active recipient", userID)
	}
	return nil
}

// requireActiveDMRecipient also protects already-open DMs and direct user-ID
// targets, so callers cannot bypass recipient validation by reusing a channel ID.
// Public/private channels and existing group conversations keep their usual
// behavior; requested recipients of new group DMs are checked when opening them.
func (c *MCPSlackClient) requireActiveDMRecipient(ctx context.Context, target string) error {
	if slackUserIDPattern.MatchString(target) {
		return c.requireActiveRecipient(ctx, target)
	}
	if strings.HasPrefix(target, "@") {
		return fmt.Errorf("cannot verify DM recipient %q: resolve an exact user or DM ID first", target)
	}
	if !strings.HasPrefix(target, "D") {
		return nil
	}
	channel, err := c.GetConversationInfoContext(ctx, &slack.GetConversationInfoInput{ChannelID: target})
	if err != nil {
		return fmt.Errorf("cannot verify recipient of DM %s; nothing sent: %w", target, err)
	}
	if channel == nil || channel.ID != target || !channel.IsIM || channel.User == "" {
		return fmt.Errorf("cannot verify recipient of DM %s; nothing sent: DM recipient metadata missing or mismatched", target)
	}
	return c.requireActiveRecipient(ctx, channel.User)
}
