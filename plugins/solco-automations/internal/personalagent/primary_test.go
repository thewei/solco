package personalagent

import (
	"testing"
)

// anchorPrimary makes the Primary first, for tests that archive or delete an
// Assistant: the first one ever created is protected, so such a test works on
// the second.
func anchorPrimary(t *testing.T, s *Store) Assistant {
	t.Helper()
	return mustAssistant(t, s, "anchor-primary", "Lead")
}

func TestFirstAssistantIsThePrimaryAndLeadsEveryList(t *testing.T) {
	s, _ := openTest(t)
	api := &API{Store: s}
	// The system "Automations" assistant is older than any Assistant the person
	// makes, and must never be named Primary.
	sys, err := s.AutomationsAssistant()
	if err != nil {
		t.Fatal(err)
	}
	if s.PrimaryAssistantID() != "" {
		t.Fatal("no ordinary Assistant yet: no Primary")
	}
	ada := mustAssistant(t, s, "a-ada-0001", "Ada")
	bob := mustAssistant(t, s, "a-bob-0001", "Bob")
	if !ada.Primary || bob.Primary || s.PrimaryAssistantID() != ada.ID {
		t.Fatalf("the first Assistant is the Primary: ada=%v bob=%v id=%s", ada.Primary, bob.Primary, s.PrimaryAssistantID())
	}
	list, _ := s.ListAssistants()
	if list[0].ID != ada.ID || !list[0].Primary {
		t.Fatalf("the Primary leads the list: %+v", list)
	}
	if sys.Primary {
		t.Fatal("the system assistant is never the Primary")
	}
	ov, err := call(t, api, "", "assistant", "overview")
	if err != nil {
		t.Fatal(err)
	}
	rows := ov["assistants"].([]any)
	if first := rows[0].(map[string]any); first["id"] != ada.ID || first["primary"] != true {
		t.Fatalf("overview leads with the Primary: %v", rows[0])
	}
}

func TestPrimaryCannotBeArchivedOrDeletedButOthersCan(t *testing.T) {
	s, _ := openTest(t)
	ada := mustAssistant(t, s, "a-ada-0001", "Ada")
	bob := mustAssistant(t, s, "a-bob-0001", "Bob")
	if _, _, err := s.ArchiveAssistant("arch-ada-01", ada.ID, ada.Revision); codeOf(asCoded(err)) != "bad_state" {
		t.Fatalf("archiving the Primary must be refused with bad_state: %v", err)
	}
	if err := s.DeleteArchivedAssistant(ada.ID, ada.Revision); err == nil {
		t.Fatal("deleting the Primary must be refused")
	}
	if cur, _ := s.GetAssistant(ada.ID); cur.Status != StatusActive {
		t.Fatalf("the Primary stays active: %s", cur.Status)
	}
	if _, _, err := s.ArchiveAssistant("arch-bob-01", bob.ID, bob.Revision); err != nil {
		t.Fatalf("an ordinary Assistant still archives: %v", err)
	}
}

func TestEnsurePrimaryHealsAMissingOrStaleMarker(t *testing.T) {
	s, _ := openTest(t)
	if _, err := s.AutomationsAssistant(); err != nil {
		t.Fatal(err)
	}
	ada := mustAssistant(t, s, "a-ada-0001", "Ada")
	mustAssistant(t, s, "a-bob-0001", "Bob")
	// A database from before the marker.
	if _, err := s.db.Exec(`DELETE FROM meta WHERE key=?`, metaPrimary); err != nil {
		t.Fatal(err)
	}
	if s.PrimaryAssistantID() != "" {
		t.Fatal("marker removed")
	}
	if id, err := s.EnsurePrimary(); err != nil || id != ada.ID {
		t.Fatalf("EnsurePrimary picks the oldest ordinary Assistant: %q %v", id, err)
	}
	// A live marker is never moved.
	if id, _ := s.EnsurePrimary(); id != ada.ID {
		t.Fatalf("marker moved to %q", id)
	}
	// A marker whose Assistant vanished falls to the next ordinary one.
	if _, err := s.db.Exec(`UPDATE assistants SET status='archived' WHERE id=?`, ada.ID); err != nil {
		t.Fatal(err)
	}
	if s.PrimaryAssistantID() != "" {
		t.Fatal("an archived Assistant is not a Primary")
	}
	if id, _ := s.EnsurePrimary(); id == "" || id == ada.ID {
		t.Fatalf("a new Primary is chosen: %q", id)
	}
}
