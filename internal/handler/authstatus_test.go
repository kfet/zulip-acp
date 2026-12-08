package handler

import (
	"context"
	"strings"
	"testing"

	"github.com/kfet/acp-kit/client"
	"github.com/kfet/acp-kit/command"
)

// authAgent is a fakeAgent that answers ACP auth/status, so the broker
// sees it as a command.AuthStatuser.
type authAgent struct {
	*fakeAgent
	st    client.AuthStatus
	calls *int
}

func (a authAgent) SupportsAuthStatus() bool { return true }

func (a authAgent) AuthStatus(context.Context) (client.AuthStatus, error) {
	*a.calls++
	return a.st, nil
}

func authHarness(t *testing.T, st client.AuthState) (*harness, *int) {
	t.Helper()
	calls := new(int)
	agent := newAgent("agent output")
	return dmCmdHarness(t, agent, func(c *Config) {
		c.Commands = command.New(authAgent{fakeAgent: agent, st: client.AuthStatus{State: st}, calls: calls})
	}), calls
}

// TestLoginPreflightRepliesInsteadOfPrompting: when the agent says the
// user is not signed in, a new conversation gets the login guidance and
// no session and no prompt.
func TestLoginPreflightRepliesInsteadOfPrompting(t *testing.T) {
	hh, calls := authHarness(t, client.AuthUnauthenticated)
	hh.deliverDM(t, humanID, "hello", humanID, botID)
	if got := hh.a.prompts; len(got) != 0 {
		t.Fatalf("prompted while signed out: %q", got)
	}
	if len(hh.s.created) != 0 {
		t.Fatalf("session created while signed out: %v", hh.s.created)
	}
	if !strings.Contains(hh.only(t), "no LLM provider connected") || *calls != 1 {
		t.Fatalf("reply = %q, calls = %d", hh.only(t), *calls)
	}
}

// TestLoginPreflightOnlyAtSessionCreation: a signed-in agent is asked
// once, when the session is made, and not again for the next message.
func TestLoginPreflightOnlyAtSessionCreation(t *testing.T) {
	hh, calls := authHarness(t, client.AuthAuthenticated)
	hh.deliverDM(t, humanID, "one", humanID, botID)
	hh.deliverDM(t, humanID, "two", humanID, botID)
	if got := hh.a.prompts; len(got) != 2 {
		t.Fatalf("prompts = %q", got)
	}
	if *calls != 1 {
		t.Fatalf("auth/status calls = %d, want 1", *calls)
	}
}

// TestStatusShowsSignedIn: `!status` carries the broker's signed-in line.
func TestStatusShowsSignedIn(t *testing.T) {
	hh, _ := authHarness(t, client.AuthUnauthenticated)
	hh.deliverDM(t, humanID, "!status", humanID, botID)
	if got := hh.only(t); !strings.Contains(got, "signed in: no") {
		t.Fatalf("reply = %q", got)
	}
}

// TestLoginPreflightSilentWhenAbstaining: chatter not aimed at the bot
// gets no login reply, and still no prompt.
func TestLoginPreflightSilentWhenAbstaining(t *testing.T) {
	calls := new(int)
	agent := newAgent("agent output")
	hh := newHarness(t, agent, func(c *Config) {
		c.Commands = command.New(authAgent{fakeAgent: agent, st: client.AuthStatus{State: client.AuthUnauthenticated}, calls: calls})
	})
	hh.deliver(t, "t", mention("hi"))
	posted := hh.z.count()
	hh.deliver(t, "t", "some chatter not aimed at the bot")
	if hh.z.count() != posted || *calls != 2 || len(agent.prompts) != 0 {
		t.Fatalf("posts %d→%d, calls %d, prompts %q", posted, hh.z.count(), *calls, agent.prompts)
	}
}
