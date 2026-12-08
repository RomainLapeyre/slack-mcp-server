package handler

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeMessagePoster records calls and returns the queued post errors in order.
type fakeMessagePoster struct {
	postErrs  []error
	joinErr   error
	postCalls int
	joinCalls int
	joined    []string
}

func (f *fakeMessagePoster) PostMessageContext(_ context.Context, channel string, _ ...slack.MsgOption) (string, string, error) {
	i := f.postCalls
	f.postCalls++
	if i < len(f.postErrs) && f.postErrs[i] != nil {
		return "", "", f.postErrs[i]
	}
	return channel, "1700000000.000100", nil
}

func (f *fakeMessagePoster) JoinConversationContext(_ context.Context, channelID string) (*slack.Channel, string, []string, error) {
	f.joinCalls++
	if f.joinErr != nil {
		return nil, "", nil, f.joinErr
	}
	f.joined = append(f.joined, channelID)
	return &slack.Channel{}, "", nil, nil
}

func TestUnitPostMessageJoiningIfNeeded(t *testing.T) {
	notInChannel := slack.SlackErrorResponse{Err: "not_in_channel"}
	const channel = "C0123456789"

	t.Run("posts without joining when the user is a member", func(t *testing.T) {
		api := &fakeMessagePoster{}
		respChannel, ts, joined, err := postMessageJoiningIfNeeded(context.Background(), api, true, channel)
		require.NoError(t, err)
		assert.Equal(t, channel, respChannel)
		assert.NotEmpty(t, ts)
		assert.False(t, joined)
		assert.Equal(t, 1, api.postCalls)
		assert.Equal(t, 0, api.joinCalls)
	})

	t.Run("does not join when auto-join is off", func(t *testing.T) {
		api := &fakeMessagePoster{postErrs: []error{notInChannel}}
		_, _, joined, err := postMessageJoiningIfNeeded(context.Background(), api, false, channel)
		require.Error(t, err)
		assert.True(t, isNotInChannelError(err), "the original Slack error is returned unchanged")
		assert.False(t, joined)
		assert.Equal(t, 1, api.postCalls)
		assert.Equal(t, 0, api.joinCalls)
	})

	t.Run("joins then posts when auto-join is on", func(t *testing.T) {
		api := &fakeMessagePoster{postErrs: []error{notInChannel}}
		respChannel, ts, joined, err := postMessageJoiningIfNeeded(context.Background(), api, true, channel)
		require.NoError(t, err)
		assert.Equal(t, channel, respChannel)
		assert.NotEmpty(t, ts)
		assert.True(t, joined)
		assert.Equal(t, 2, api.postCalls)
		assert.Equal(t, []string{channel}, api.joined)
	})

	t.Run("does not join on other errors", func(t *testing.T) {
		api := &fakeMessagePoster{postErrs: []error{slack.SlackErrorResponse{Err: "channel_not_found"}}}
		_, _, joined, err := postMessageJoiningIfNeeded(context.Background(), api, true, channel)
		require.Error(t, err)
		assert.False(t, joined)
		assert.Equal(t, 1, api.postCalls)
		assert.Equal(t, 0, api.joinCalls)
	})

	t.Run("reports the join error and does not post again", func(t *testing.T) {
		joinErr := slack.SlackErrorResponse{Err: "method_not_supported_for_channel_type"}
		api := &fakeMessagePoster{postErrs: []error{notInChannel}, joinErr: joinErr}
		_, _, joined, err := postMessageJoiningIfNeeded(context.Background(), api, true, channel)
		require.Error(t, err)
		var wrapped slack.SlackErrorResponse
		require.ErrorAs(t, err, &wrapped)
		assert.Equal(t, joinErr.Err, wrapped.Err)
		assert.Contains(t, err.Error(), "could not join")
		assert.False(t, joined)
		assert.Equal(t, 1, api.postCalls)
		assert.Equal(t, 1, api.joinCalls)
	})

	t.Run("says the channel was joined when the second post fails", func(t *testing.T) {
		secondErr := slack.SlackErrorResponse{Err: "restricted_action"}
		api := &fakeMessagePoster{postErrs: []error{notInChannel, secondErr}}
		_, _, joined, err := postMessageJoiningIfNeeded(context.Background(), api, true, channel)
		require.Error(t, err)
		var wrapped slack.SlackErrorResponse
		require.ErrorAs(t, err, &wrapped)
		assert.Equal(t, secondErr.Err, wrapped.Err)
		assert.Contains(t, err.Error(), "joined channel")
		assert.True(t, joined)
		assert.Equal(t, 2, api.postCalls, "the post is retried once only")
		assert.Equal(t, 1, api.joinCalls)
	})
}

func TestUnitIsNotInChannelError(t *testing.T) {
	assert.False(t, isNotInChannelError(nil))
	assert.True(t, isNotInChannelError(slack.SlackErrorResponse{Err: "not_in_channel"}))
	assert.True(t, isNotInChannelError(fmt.Errorf("post failed: %w", slack.SlackErrorResponse{Err: "not_in_channel"})))
	assert.True(t, isNotInChannelError(errors.New("not_in_channel")))
	assert.False(t, isNotInChannelError(slack.SlackErrorResponse{Err: "channel_not_found"}))
	assert.False(t, isNotInChannelError(errors.New("is_archived")))
}

func TestUnitIsAddMessageAutoJoinEnabled(t *testing.T) {
	tests := []struct {
		value string
		want  bool
	}{
		{"", false},
		{"false", false},
		{"0", false},
		{"no", false},
		{"C0123456789", false},
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{" true ", true},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%q", tt.value), func(t *testing.T) {
			t.Setenv("SLACK_MCP_ADD_MESSAGE_AUTO_JOIN", tt.value)
			assert.Equal(t, tt.want, IsAddMessageAutoJoinEnabled())
		})
	}
}
