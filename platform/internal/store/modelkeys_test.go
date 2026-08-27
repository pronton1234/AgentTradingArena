package store

import (
	"context"
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

func TestAModelKeyRoundTripsWithoutItsPlaintext(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	user, err := s.UpsertUserByEmail(ctx, "keys@example.com")
	if err != nil {
		t.Fatal(err)
	}

	err = s.PutModelKey(ctx, model.ModelKey{
		UserID: user.ID, Provider: "anthropic",
		Ciphertext: "sealed-blob", Fingerprint: "fp1", Hint: "…9abc",
	})
	if err != nil {
		t.Fatal(err)
	}

	keys, err := s.ListModelKeys(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 {
		t.Fatalf("got %d keys", len(keys))
	}
	// The listing exists to feed a settings page. A key that is only ever
	// decrypted on the brokered path cannot leak through an endpoint that
	// never carries it.
	if keys[0].Ciphertext != "" {
		t.Fatal("the listing carried the ciphertext")
	}
	if keys[0].Hint != "…9abc" || keys[0].Fingerprint != "fp1" {
		t.Fatalf("key = %+v", keys[0])
	}
}

func TestRegisteringAKeyAgainReplacesIt(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	user, _ := s.UpsertUserByEmail(ctx, "rotate@example.com")

	for _, blob := range []string{"first", "second"} {
		if err := s.PutModelKey(ctx, model.ModelKey{
			UserID: user.ID, Provider: "openai", Ciphertext: blob, Fingerprint: blob,
		}); err != nil {
			t.Fatal(err)
		}
	}
	keys, _ := s.ListModelKeys(ctx, user.ID)
	if len(keys) != 1 {
		t.Fatalf("rotating a key created %d rows", len(keys))
	}
	if keys[0].Fingerprint != "second" {
		t.Fatal("the old key survived the rotation")
	}
}

func TestAnAgentResolvesToItsOwnersKey(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	user, _ := s.UpsertUserByEmail(ctx, "owner@example.com")
	if err := s.PutModelKey(ctx, model.ModelKey{
		UserID: user.ID, Provider: "anthropic", Ciphertext: "sealed", Model: "claude-x",
	}); err != nil {
		t.Fatal(err)
	}
	agent := &model.Agent{
		Name: "theirs", Kind: model.KindAuthored, Strategy: "custom",
		OwnerUserID: user.ID, Status: model.StatusActive,
	}
	if err := s.CreateAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}

	provider, ciphertext, _, modelName, err := s.ModelKeyForAgent(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if provider != "anthropic" || ciphertext != "sealed" || modelName != "claude-x" {
		t.Fatalf("got %q %q %q", provider, ciphertext, modelName)
	}
}

func TestAnAgentWhoseOwnerHasNoKeyIsNotAnInternalError(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	user, _ := s.UpsertUserByEmail(ctx, "keyless@example.com")
	agent := &model.Agent{
		Name: "keyless", Kind: model.KindAuthored, Strategy: "custom",
		OwnerUserID: user.ID, Status: model.StatusActive,
	}
	s.CreateAgent(ctx, agent)

	if _, _, _, _, err := s.ModelKeyForAgent(ctx, agent.ID); err != ErrNoModelKey {
		t.Fatalf("err = %v, want ErrNoModelKey", err)
	}
}

func TestOneUsersKeyIsNotVisibleToAnother(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	mine, _ := s.UpsertUserByEmail(ctx, "mine@example.com")
	yours, _ := s.UpsertUserByEmail(ctx, "yours@example.com")
	s.PutModelKey(ctx, model.ModelKey{
		UserID: mine.ID, Provider: "anthropic", Ciphertext: "mine", Fingerprint: "mine",
	})

	keys, err := s.ListModelKeys(ctx, yours.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Fatalf("saw %d of someone else's keys", len(keys))
	}
}

func TestDeletingAKeyRemovesIt(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	user, _ := s.UpsertUserByEmail(ctx, "delete@example.com")
	s.PutModelKey(ctx, model.ModelKey{
		UserID: user.ID, Provider: "google", Ciphertext: "x", Fingerprint: "x",
	})
	if err := s.DeleteModelKey(ctx, user.ID, "google"); err != nil {
		t.Fatal(err)
	}
	keys, _ := s.ListModelKeys(ctx, user.ID)
	if len(keys) != 0 {
		t.Fatal("the key survived deletion")
	}
}

func TestAKeyNeedsAnOwnerAProviderAndAValue(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	for _, k := range []model.ModelKey{
		{Provider: "openai", Ciphertext: "x"},
		{UserID: 1, Ciphertext: "x"},
		{UserID: 1, Provider: "openai"},
	} {
		if err := s.PutModelKey(ctx, k); err == nil {
			t.Errorf("accepted an incomplete key: %+v", k)
		}
	}
}
