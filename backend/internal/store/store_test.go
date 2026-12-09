package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The tests run against SQLite by default. With TEST_DB=postgres they run
// against PostgreSQL: TEST_DATABASE_URL points at a server where the user may
// create databases (e.g. postgres://postgres@127.0.0.1:5432/postgres); each
// test gets a throwaway database that is dropped afterwards.

func testTarget(t *testing.T) string {
	t.Helper()
	if os.Getenv("TEST_DB") != "postgres" {
		return filepath.Join(t.TempDir(), "test.db")
	}
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Fatal("TEST_DB=postgres needs TEST_DATABASE_URL")
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "ebifly_test_" + hex.EncodeToString(b)
	adb, err := sql.Open("pgx", admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adb.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = adb.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
		adb.Close()
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(testTarget(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustRoom(t *testing.T, s *Store, id, code string) *Room {
	t.Helper()
	r, err := s.CreateRoom(context.Background(), id, code)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRooms(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	mustRoom(t, s, "r1", "ABCDEF")
	if _, err := s.CreateRoom(ctx, "r2", "ABCDEF"); err == nil {
		t.Fatal("duplicate room code should fail")
	}
	r, err := s.GetRoomByCode(ctx, "ABCDEF")
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "r1" || r.Phase != PhaseVoting || r.RoundNumber != 1 || r.Topic.Valid {
		t.Fatalf("unexpected room %+v", r)
	}
	if r.CreatedAt < time.Now().Add(-time.Minute).UnixMilli() {
		t.Fatalf("created_at should be ms epoch, got %d", r.CreatedAt)
	}
	if _, err := s.GetRoomByCode(ctx, "abcdef"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("room codes are case-sensitive, got %v", err)
	}
	if _, err := s.GetRoom(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.SetRoomTopic(ctx, "r1", "story 1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRoomPhase(ctx, "r1", PhaseRevealed); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchRoom(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	r, _ = s.GetRoom(ctx, "r1")
	if r.Topic.String != "story 1" || r.Phase != PhaseRevealed {
		t.Fatalf("unexpected room %+v", r)
	}
	if err := s.SetRoomTopic(ctx, "r1", ""); err != nil {
		t.Fatal(err)
	}
	r, _ = s.GetRoom(ctx, "r1")
	if r.Topic.Valid {
		t.Fatal("empty topic should be NULL")
	}
}

func TestParticipantsVotesAndAdvance(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	mustRoom(t, s, "r1", "ROOM01")
	p1 := &Participant{ID: "p1", RoomID: "r1", Name: "alice"}
	if err := s.UpsertParticipant(ctx, p1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	p2 := &Participant{ID: "p2", RoomID: "r1", Name: "bob"}
	if err := s.UpsertParticipant(ctx, p2); err != nil {
		t.Fatal(err)
	}
	// Re-joining keeps joined_at (and thus the order) but takes the new name.
	if err := s.UpsertParticipant(ctx, &Participant{ID: "p1", RoomID: "r1", Name: "alice2"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateParticipantMode(ctx, "p2", ModeSpectator); err != nil {
		t.Fatal(err)
	}
	ps, err := s.ListParticipants(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].ID != "p1" || ps[0].Name != "alice2" || ps[1].DefaultMode != ModeSpectator {
		t.Fatalf("unexpected participants %+v %+v", ps[0], ps[1])
	}
	if err := s.UpdateParticipantName(ctx, "p2", "bobby"); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchParticipant(ctx, "p2"); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetParticipant(ctx, "p2")
	if err != nil || p.Name != "bobby" {
		t.Fatalf("got %+v %v", p, err)
	}
	if _, err := s.GetParticipant(ctx, "zz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	if err := s.UpsertVote(ctx, &Vote{ParticipantID: "p1", RoomID: "r1", RoundNumber: 1, Value: sql.NullString{String: "5", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertVote(ctx, &Vote{ParticipantID: "p2", RoomID: "r1", RoundNumber: 1, IsSpectating: true}); err != nil {
		t.Fatal(err)
	}
	// Changing the vote overwrites the row.
	if err := s.UpsertVote(ctx, &Vote{ParticipantID: "p1", RoomID: "r1", RoundNumber: 1, Value: sql.NullString{String: "8", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	vs, err := s.ListVotes(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*Vote{}
	for _, v := range vs {
		got[v.ParticipantID] = v
	}
	if len(vs) != 2 || got["p1"].Value.String != "8" || got["p1"].IsSpectating || !got["p2"].IsSpectating || got["p2"].Value.Valid {
		t.Fatalf("unexpected votes %+v %+v", got["p1"], got["p2"])
	}

	sums, err := s.ListRoomSummaries(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 1 || sums[0].ParticipantCnt != 2 || sums[0].OnlineIshCnt != 2 || sums[0].VotesThisRound != 1 || sums[0].SpectatorsRound != 1 {
		t.Fatalf("unexpected summary %+v", sums[0])
	}

	if err := s.SetRoomTopic(ctx, "r1", "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.AdvanceRound(ctx, "r1")
	if err != nil || n != 2 {
		t.Fatalf("AdvanceRound = %d, %v", n, err)
	}
	r, _ := s.GetRoom(ctx, "r1")
	if r.RoundNumber != 2 || r.Topic.Valid || r.Phase != PhaseVoting {
		t.Fatalf("unexpected room after advance %+v", r)
	}
	if vs, _ := s.ListVotes(ctx, "r1"); len(vs) != 0 {
		t.Fatalf("votes should be cleared, got %d", len(vs))
	}

	// Deleting a participant cascades to their vote.
	if err := s.UpsertVote(ctx, &Vote{ParticipantID: "p2", RoomID: "r1", RoundNumber: 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteParticipant(ctx, "p2"); err != nil {
		t.Fatal(err)
	}
	if vs, _ := s.ListVotes(ctx, "r1"); len(vs) != 0 {
		t.Fatalf("vote should cascade, got %d", len(vs))
	}
}

func TestSettingsAndTTL(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	d, err := s.GetRetentionDays(ctx)
	if err != nil || d != DefaultRetentionDays {
		t.Fatalf("default retention = %d, %v", d, err)
	}
	if err := s.SetRetentionDays(ctx, 0); err == nil {
		t.Fatal("0 days should be rejected")
	}
	if err := s.SetRetentionDays(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GetRetentionDays(ctx); d != 30 {
		t.Fatalf("retention = %d", d)
	}

	now := time.Now().UnixMilli()
	day := int64(86400000)
	for _, r := range []struct {
		id, code string
		age      int64
	}{{"old", "OLD001", 10}, {"keep", "KEEP01", 10}, {"new", "NEW001", 1}} {
		mustRoom(t, s, r.id, r.code)
		if _, err := s.db.ExecContext(ctx, `UPDATE rooms SET last_active_at = ? WHERE id = ?`, now-r.age*day, r.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertParticipant(ctx, &Participant{ID: "p", RoomID: "old", Name: "x"}); err != nil {
		t.Fatal(err)
	}
	// 365 days * 86400000 ms does not fit in 32 bits.
	days := MaxRetentionDays
	if n, err := s.SetRoomRetentionDays(ctx, "KEEP01", &days); err != nil || n != 1 {
		t.Fatalf("SetRoomRetentionDays = %d, %v", n, err)
	}
	if n, err := s.SetRoomAdminNote(ctx, "KEEP01", "memo"); err != nil || n != 1 {
		t.Fatalf("SetRoomAdminNote = %d, %v", n, err)
	}
	if n, _ := s.SetRoomAdminNote(ctx, "NOPE00", "memo"); n != 0 {
		t.Fatalf("unknown code updated %d rows", n)
	}
	deleted, err := s.DeleteExpiredRooms(ctx, now, 7)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteExpiredRooms = %d, %v", deleted, err)
	}
	if _, err := s.GetParticipant(ctx, "p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("participant should cascade, got %v", err)
	}
	sums, err := s.ListRoomSummaries(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 2 || sums[0].Code != "NEW001" || sums[1].RetentionDays.Int64 != 365 || sums[1].AdminNote.String != "memo" {
		t.Fatalf("unexpected summaries %+v / %+v", sums[0], sums[1])
	}
	if n, err := s.SetRoomRetentionDays(ctx, "KEEP01", nil); err != nil || n != 1 {
		t.Fatalf("clear override = %d, %v", n, err)
	}
	if n, _ := s.SetRoomAdminNote(ctx, "KEEP01", ""); n != 1 {
		t.Fatal("clear note")
	}
	if deleted, _ := s.DeleteExpiredRooms(ctx, now, 7); deleted != 1 {
		t.Fatalf("KEEP01 should expire after clearing its override, deleted %d", deleted)
	}
	if n, err := s.DeleteRoom(ctx, "NEW001"); err != nil || n != 1 {
		t.Fatalf("DeleteRoom = %d, %v", n, err)
	}
}

func TestTotals(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	tot, err := s.Totals(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if *tot != (Totals{}) {
		t.Fatalf("empty totals %+v", tot)
	}
	mustRoom(t, s, "r1", "ROOM01")
	mustRoom(t, s, "r2", "ROOM02")
	if err := s.UpsertParticipant(ctx, &Participant{ID: "p", RoomID: "r1", Name: "x"}); err != nil {
		t.Fatal(err)
	}
	tot, err = s.Totals(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if *tot != (Totals{Rooms: 2, ActiveRooms: 2, RoomsCreatedToday: 2, Participants: 1, OnlineParticipants: 1}) {
		t.Fatalf("totals %+v", tot)
	}
}

// The server and admin containers open the same database at the same time.
func TestConcurrentOpen(t *testing.T) {
	target := testTarget(t)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(target)
			if err != nil {
				errs <- err
				return
			}
			errs <- s.Close()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRebind(t *testing.T) {
	if got := rebind(true, `a = ? AND b IN (?, ?)`); got != `a = $1 AND b IN ($2, $3)` {
		t.Fatal(got)
	}
	if got := rebind(false, `a = ?`); got != `a = ?` {
		t.Fatal(got)
	}
}
