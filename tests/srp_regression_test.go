package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-auth-01"
)

func TestWrongPasswordRejectedForManyRandomSalts(t *testing.T) {
	for iteration := 0; iteration < 100; iteration++ {
		e, cred := newSRPExchange(t, 100, 4)
		public := srpPublic(t, 6)
		hs, err := e.BeginHandshake("alice", cred.Generation, public, cred.GroupFingerprint)
		if err != nil {
			t.Fatalf("iteration %d Begin failed: %v", iteration, err)
		}
		proof, err := e.ClientProof(hs.ID, "wrong password", "6")
		if err != nil {
			t.Fatalf("iteration %d ClientProof failed: %v", iteration, err)
		}
		if _, err := e.VerifyClient(hs.ID, proof); !errors.Is(err, impl.ErrVerificationFailed) {
			t.Fatalf("iteration %d wrong proof accepted with error=%v", iteration, err)
		}
	}
}

func TestSnapshotRestoresProofBindingAndSession(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewSrpVerifierExchange(impl.SrpConfig{
		Prime: "23", Generator: "5", ModulusBits: 64, MaxHandshakes: 100, MaxPending: 4,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	hs, err := restored.BeginHandshake("alice", cred.Generation, srpPublic(t, 6), cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("Begin after restore failed: %v", err)
	}
	m1, err := restored.ClientProof(hs.ID, "correct horse", "6")
	if err != nil {
		t.Fatalf("ClientProof after restore failed: %v", err)
	}
	m2, err := restored.VerifyClient(hs.ID, m1)
	if err != nil {
		t.Fatalf("VerifyClient after restore failed: %v", err)
	}
	if err := restored.VerifyServer(hs.ID, m2); err != nil {
		t.Fatalf("VerifyServer after restore failed: %v", err)
	}
	key, err := restored.SessionKey(hs.ID)
	if err != nil || len(key) == 0 {
		t.Fatalf("SessionKey after restore key=%x err=%v", key, err)
	}
}
