package store

// Limits: import par PBKDF2 chakkar ki upari seema.
// Haath se banayi file zyada chakkar likhkar server ko CPU me
// fasa nahi sakti, aur apne export ki file (600k) hamesha chalegi.

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestCheckpointPBKDF2Limit(t *testing.T) {
	// Seema apne export se upar honi chahiye (warna apni hi file
	// import nahi hogi), par dugne se zyada nahi (CPU bojh bandha
	// rahe).
	if checkpointMaxIter < checkpointIter {
		t.Fatalf("seema %d apne export ke %d se kam hai", checkpointMaxIter, checkpointIter)
	}
	if checkpointMaxIter > 2*checkpointIter {
		t.Fatalf("seema %d export ke dugne %d se zyada hai", checkpointMaxIter, 2*checkpointIter)
	}

	pass := "mera-gupt-passphrase-123"
	sealed, err := encryptCheckpoint(pass, []byte(`{"version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	var env checkpointEnvelope
	if err := json.Unmarshal(sealed, &env); err != nil {
		t.Fatal(err)
	}

	// Seema se zyada chakkar (purani 5M wali nakli file samet):
	// PBKDF2 chale bina, turant BadFile.
	for _, iter := range []int{checkpointMaxIter + 1, 5_000_000} {
		bad := env
		bad.Iterations = iter
		raw, _ := json.Marshal(bad)
		start := time.Now()
		if _, err := decryptCheckpoint(pass, raw); !errors.Is(err, ErrCheckpointBadFile) {
			t.Fatalf("%d chakkar par ErrCheckpointBadFile chahiye tha, mila %v", iter, err)
		}
		if took := time.Since(start); took > time.Second {
			t.Fatalf("%d chakkar wali file ne %v liya — PBKDF2 chal gaya lagta hai", iter, took)
		}
	}

	// Seema ke barabar chakkar seema par nahi rukta: KDF chalta
	// hai aur phir GCM fail hota hai (BadPassphrase), BadFile nahi.
	atCap := env
	atCap.Iterations = checkpointMaxIter
	raw, _ := json.Marshal(atCap)
	if _, err := decryptCheckpoint(pass, raw); !errors.Is(err, ErrCheckpointBadPassphrase) {
		t.Fatalf("seema-barabar chakkar par ErrCheckpointBadPassphrase chahiye tha, mila %v", err)
	}

	// Apni asal file ab bhi khulti hai.
	if _, err := decryptCheckpoint(pass, sealed); err != nil {
		t.Fatalf("apni export file nahi khuli: %v", err)
	}
}
