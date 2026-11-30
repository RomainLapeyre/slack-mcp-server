package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testRecipient = "UG9T9NFL3"
const testDM = "D07Q22QESP4"

func recipientTestClient(t *testing.T, handler http.HandlerFunc) *MCPSlackClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &MCPSlackClient{slackClient: slack.New("test-token", slack.OptionAPIURL(srv.URL+"/"))}
}

func recipientJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func TestUnitDMMessageRecipientSafety(t *testing.T) {
	for _, tc := range []struct {
		name, target, infoError, userError, responseID, wantError string
		deleted, missingUser, missingRecipient, notIM             bool
		wantSent, wantInfo, wantUser                              int32
	}{
		{name: "deactivated recipient in existing DM", target: testDM, deleted: true, wantError: "deactivated", wantInfo: 1, wantUser: 1},
		{name: "active recipient in existing DM", target: testDM, wantSent: 1, wantInfo: 1, wantUser: 1},
		{name: "deactivated raw user ID", target: testRecipient, deleted: true, wantError: "deactivated", wantUser: 1},
		{name: "active raw user ID", target: testRecipient, wantSent: 1, wantUser: 1},
		{name: "unverified handle", target: "@old.handle", wantError: "resolve an exact"},
		{name: "DM lookup failure", target: testDM, infoError: "channel_not_found", wantError: "cannot verify recipient", wantInfo: 1},
		{name: "DM without recipient", target: testDM, missingRecipient: true, wantError: "metadata missing", wantInfo: 1},
		{name: "DM metadata is not an IM", target: testDM, notIM: true, wantError: "metadata missing", wantInfo: 1},
		{name: "user lookup failure", target: testDM, userError: "user_not_found", wantError: "cannot verify active", wantInfo: 1, wantUser: 1},
		{name: "missing live profile", target: testDM, missingUser: true, wantError: "profile missing", wantInfo: 1, wantUser: 1},
		{name: "mismatched live profile", target: testDM, responseID: "UOTHER", wantError: "profile missing or mismatched", wantInfo: 1, wantUser: 1},
		{name: "ordinary channel unaffected", target: "C123", wantSent: 1},
		{name: "existing group conversation unaffected", target: "G123", wantSent: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent, infoCalls, userCalls atomic.Int32
			client := recipientTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				require.NoError(t, r.ParseForm())
				switch r.URL.Path {
				case "/conversations.info":
					infoCalls.Add(1)
					assert.Equal(t, testDM, r.Form.Get("channel"))
					if tc.infoError != "" {
						recipientJSON(w, map[string]any{"ok": false, "error": tc.infoError})
						return
					}
					userID := testRecipient
					if tc.missingRecipient {
						userID = ""
					}
					recipientJSON(w, map[string]any{"ok": true, "channel": map[string]any{"id": testDM, "is_im": !tc.notIM, "user": userID}})
				case "/users.info":
					userCalls.Add(1)
					// This must use the standard single-profile API, never a cached
					// name match or the batch "users" parameter.
					assert.Equal(t, testRecipient, r.Form.Get("user"))
					assert.Empty(t, r.Form.Get("users"))
					if tc.userError != "" {
						recipientJSON(w, map[string]any{"ok": false, "error": tc.userError})
						return
					}
					if tc.missingUser {
						recipientJSON(w, map[string]any{"ok": true})
						return
					}
					id := testRecipient
					if tc.responseID != "" {
						id = tc.responseID
					}
					recipientJSON(w, map[string]any{"ok": true, "user": map[string]any{"id": id, "deleted": tc.deleted}})
				case "/chat.postMessage":
					sent.Add(1)
					assert.Equal(t, tc.target, r.Form.Get("channel"))
					recipientJSON(w, map[string]any{"ok": true, "channel": tc.target, "ts": "1234567890.123456"})
				default:
					t.Errorf("unexpected Slack API call: %s", r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
				}
			})
			_, _, err := client.PostMessageContext(context.Background(), tc.target, slack.MsgOptionText("approved message", false))
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantSent, sent.Load(), "blocked recipients must never reach chat.postMessage")
			assert.Equal(t, tc.wantInfo, infoCalls.Load())
			assert.Equal(t, tc.wantUser, userCalls.Load())
		})
	}
}

func TestUnitOpenConversationRecipientSafety(t *testing.T) {
	for _, tc := range []struct {
		name, wantError string
		users           []string
		deleted         string
		wantOpen        int32
	}{
		{name: "active recipient", users: []string{testRecipient}, wantOpen: 1},
		{name: "deactivated raw ID", users: []string{testRecipient}, deleted: testRecipient, wantError: "deactivated"},
		{name: "group with deactivated recipient", users: []string{"UACTIVE", testRecipient}, deleted: testRecipient, wantError: "deactivated"},
		{name: "empty recipients", wantError: "without verified recipients"},
		{name: "unresolved recipient", users: []string{"@old.handle"}, wantError: "resolve an exact"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opened atomic.Int32
			client := recipientTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				require.NoError(t, r.ParseForm())
				switch r.URL.Path {
				case "/users.info":
					id := r.Form.Get("user")
					assert.Contains(t, tc.users, id)
					recipientJSON(w, map[string]any{"ok": true, "user": map[string]any{"id": id, "deleted": id == tc.deleted}})
				case "/conversations.open":
					opened.Add(1)
					recipientJSON(w, map[string]any{"ok": true, "channel": map[string]any{"id": testDM, "is_im": true, "user": testRecipient}})
				default:
					t.Errorf("unexpected Slack API call: %s", r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
				}
			})
			_, _, _, err := client.OpenConversationContext(context.Background(), &slack.OpenConversationParameters{Users: tc.users})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantOpen, opened.Load(), "invalid recipients must never reach conversations.open")
		})
	}
}

func TestUnitDMRecipientRecheckedAfterOpening(t *testing.T) {
	var deleted atomic.Bool
	var sent, userChecks atomic.Int32
	client := recipientTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users.info":
			userChecks.Add(1)
			recipientJSON(w, map[string]any{"ok": true, "user": map[string]any{"id": testRecipient, "deleted": deleted.Load()}})
		case "/conversations.open", "/conversations.info":
			recipientJSON(w, map[string]any{"ok": true, "channel": map[string]any{"id": testDM, "is_im": true, "user": testRecipient}})
		case "/chat.postMessage":
			sent.Add(1)
			recipientJSON(w, map[string]any{"ok": true, "channel": testDM, "ts": "1234567890.123456"})
		default:
			t.Errorf("unexpected Slack API call: %s", r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	channel, _, _, err := client.OpenConversationContext(context.Background(), &slack.OpenConversationParameters{Users: []string{testRecipient}})
	require.NoError(t, err)
	deleted.Store(true)
	_, _, err = client.PostMessageContext(context.Background(), channel.ID, slack.MsgOptionText("must not be delivered", false))
	require.ErrorContains(t, err, "deactivated")
	assert.Equal(t, int32(2), userChecks.Load(), "an earlier successful open must not substitute for a fresh profile check")
	assert.Zero(t, sent.Load())
}

func TestUnitDMFileShareRecipientSafety(t *testing.T) {
	client := recipientTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.info":
			recipientJSON(w, map[string]any{"ok": true, "channel": map[string]any{"id": testDM, "is_im": true, "user": testRecipient}})
		case "/users.info":
			recipientJSON(w, map[string]any{"ok": true, "user": map[string]any{"id": testRecipient, "deleted": true}})
		default:
			t.Errorf("blocked file share reached Slack API: %s", r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	_, err := client.UploadFileContext(context.Background(), slack.UploadFileParameters{Channel: testDM, Content: "private", Filename: "test.txt"})
	require.ErrorContains(t, err, "deactivated")
}

func TestUnitExactUserSearchReportsDeactivation(t *testing.T) {
	client := recipientTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "/users.info", r.URL.Path)
		assert.Equal(t, testRecipient, r.Form.Get("user"))
		recipientJSON(w, map[string]any{"ok": true, "user": map[string]any{"id": testRecipient, "name": "old.profile", "deleted": true}})
	})
	// No user cache is loaded. Exact-ID lookup still uses the live API and
	// returns the deactivation flag rather than an ambiguous "not found".
	ap := &ApiProvider{client: client}
	users, err := ap.SearchUsers(context.Background(), testRecipient, 1)
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, testRecipient, users[0].ID)
	assert.True(t, users[0].Deleted)
}
