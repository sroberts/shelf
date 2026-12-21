package kosync

import (
	"errors"
	"testing"
)

func storeWithReader(t *testing.T, names ...string) *Store {
	t.Helper()
	s := newStore(t)
	for _, n := range names {
		if err := s.CreateUser(n, PasswordKey("password-"+n)); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestEnqueueDeliveryNeedsAnAccount(t *testing.T) {
	s := newStore(t)
	if _, _, err := s.EnqueueDelivery("nobody", "abc", "Title", ""); !errors.Is(err, ErrNoSuchUser) {
		t.Fatalf("err = %v, want ErrNoSuchUser", err)
	}
}

func TestEnqueueDeliveryIsIdempotentWhilePending(t *testing.T) {
	s := storeWithReader(t, "x4")
	first, created, err := s.EnqueueDelivery("x4", "abc", "Title", "")
	if err != nil || !created {
		t.Fatalf("first enqueue: created=%v err=%v", created, err)
	}
	if first.Source != DeliverySourceManual || !first.Pending() {
		t.Errorf("first = %+v", first)
	}
	again, created, err := s.EnqueueDelivery("x4", "abc", "Title", "")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("second enqueue: created=%v id=%d (want %d) err=%v", created, again.ID, first.ID, err)
	}
	all, _ := s.Deliveries("", false)
	if len(all) != 1 {
		t.Errorf("rows = %d, want 1", len(all))
	}
}

func TestDeliveryLifecycle(t *testing.T) {
	s := storeWithReader(t, "x4")
	d, _, err := s.EnqueueDelivery("x4", "abc", "Title", "")
	if err != nil {
		t.Fatal(err)
	}

	if err := s.RecordDeliveryAttempt("x4", d.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeliverySent("x4", d.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Delivery("x4", d.ID)
	if got.Attempts != 1 || got.SentAt == 0 || !got.Pending() {
		t.Fatalf("after send = %+v, want 1 attempt, sent, still pending", got)
	}
	if pending, _ := s.Deliveries("x4", true); len(pending) != 1 {
		t.Errorf("a sent but unconfirmed delivery must stay pending, got %d", len(pending))
	}

	if err := s.AckDelivery("x4", d.ID); err != nil {
		t.Fatal(err)
	}
	acked, _ := s.Delivery("x4", d.ID)
	if acked.Pending() {
		t.Fatal("ack did not mark it delivered")
	}
	// A repeated ack keeps the first time.
	if err := s.AckDelivery("x4", d.ID); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Delivery("x4", d.ID); again.DeliveredAt != acked.DeliveredAt {
		t.Errorf("repeated ack moved delivered_at from %d to %d", acked.DeliveredAt, again.DeliveredAt)
	}
	if pending, _ := s.Deliveries("x4", true); len(pending) != 0 {
		t.Errorf("pending after ack = %d, want 0", len(pending))
	}

	// Asking again resends it.
	re, created, err := s.EnqueueDelivery("x4", "abc", "Title", "")
	if err != nil || !created || re.ID != d.ID || !re.Pending() || re.SentAt != 0 || re.Attempts != 0 {
		t.Errorf("requeue = %+v created=%v err=%v, want the same row reset to pending", re, created, err)
	}
}

func TestDeliveriesAreAnAccountsOwn(t *testing.T) {
	s := storeWithReader(t, "x4", "other")
	d, _, _ := s.EnqueueDelivery("x4", "abc", "Title", "")

	if _, err := s.Delivery("other", d.ID); !errors.Is(err, ErrNoDelivery) {
		t.Errorf("other account read: err = %v, want ErrNoDelivery", err)
	}
	for name, fn := range map[string]func(string, int64) error{
		"attempt": s.RecordDeliveryAttempt, "sent": s.MarkDeliverySent, "ack": s.AckDelivery,
	} {
		if err := fn("other", d.ID); !errors.Is(err, ErrNoDelivery) {
			t.Errorf("%s by another account: err = %v, want ErrNoDelivery", name, err)
		}
	}
	if got, _ := s.Delivery("x4", d.ID); !got.Pending() || got.Attempts != 0 {
		t.Errorf("another account changed it: %+v", got)
	}
	if mine, _ := s.Deliveries("other", false); len(mine) != 0 {
		t.Errorf("other account lists %d deliveries, want 0", len(mine))
	}
}

func TestCancelDelivery(t *testing.T) {
	s := storeWithReader(t, "x4")
	d, _, _ := s.EnqueueDelivery("x4", "abc", "Title", "")
	if err := s.CancelDelivery(d.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelDelivery(d.ID); !errors.Is(err, ErrNoDelivery) {
		t.Errorf("second cancel: err = %v, want ErrNoDelivery", err)
	}
}

func TestMoveDeliveriesFollowsAnEdit(t *testing.T) {
	s := storeWithReader(t, "x4", "other")
	moved, _, _ := s.EnqueueDelivery("x4", "old", "Title", "")
	// other has both hashes queued: the row at the new hash is kept.
	_, _, _ = s.EnqueueDelivery("other", "old", "Title", "")
	keep, _, _ := s.EnqueueDelivery("other", "new", "Title", "")

	if err := s.MoveDeliveries("old", "new"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Delivery("x4", moved.ID); got == nil || got.SHA256 != "new" {
		t.Errorf("x4 delivery = %+v, want it at the new hash", got)
	}
	others, _ := s.Deliveries("other", false)
	if len(others) != 1 || others[0].ID != keep.ID {
		t.Errorf("other deliveries = %+v, want only the row already at the new hash", others)
	}
}

func TestDeleteUserRemovesDeliveries(t *testing.T) {
	s := storeWithReader(t, "x4")
	_, _, _ = s.EnqueueDelivery("x4", "abc", "Title", "")
	if err := s.DeleteUser("x4"); err != nil {
		t.Fatal(err)
	}
	// A later account of the same name must not inherit the queue.
	if err := s.CreateUser("x4", PasswordKey("password-again")); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Deliveries("x4", false); len(got) != 0 {
		t.Errorf("new account inherited %d deliveries", len(got))
	}
}

func TestEnqueueNewDeliveryNeverResends(t *testing.T) {
	s := storeWithReader(t, "x4")
	queued, err := s.EnqueueNewDelivery("x4", "abc", "Title", DeliverySourceShelf+"Mail")
	if err != nil || !queued {
		t.Fatalf("first: queued=%v err=%v", queued, err)
	}
	all, _ := s.Deliveries("x4", false)
	if len(all) != 1 || all[0].Source != "shelf:Mail" {
		t.Fatalf("deliveries = %+v", all)
	}
	if err := s.AckDelivery("x4", all[0].ID); err != nil {
		t.Fatal(err)
	}

	// Confirmed, then asked for again automatically: still confirmed. The
	// manual form would put it back on the queue.
	queued, err = s.EnqueueNewDelivery("x4", "abc", "Title", DeliverySourceShelf+"Other")
	if err != nil || queued {
		t.Fatalf("again: queued=%v err=%v", queued, err)
	}
	d, _ := s.Delivery("x4", all[0].ID)
	if d.Pending() || d.Source != "shelf:Mail" {
		t.Errorf("after a second automatic enqueue: %+v", d)
	}

	if _, err := s.EnqueueNewDelivery("nobody", "abc", "Title", ""); !errors.Is(err, ErrNoSuchUser) {
		t.Errorf("unknown account: err = %v, want ErrNoSuchUser", err)
	}
}
