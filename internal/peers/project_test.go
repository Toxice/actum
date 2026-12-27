package peers

import (
	"path/filepath"
	"testing"
)

func TestProjectScopedReachIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hub")

	globalBob := Reach{Name: "bob", URL: "https://bob-global.example", Key: "kg", HubKey: "hg", SessionKey: "sg"}
	projABob := Reach{Name: "bob", Project: "proj_a", Relay: "https://relay-a.example", Key: "ka", HubKey: "ha", SessionKey: "sa"}
	projBBob := Reach{Name: "bob", Project: "proj_b", Relay: "https://relay-b.example", Key: "kb", HubKey: "hb", SessionKey: "sb"}

	for _, r := range []Reach{globalBob, projABob, projBBob} {
		if err := Put(dir, r); err != nil {
			t.Fatal(err)
		}
	}

	if all, err := List(dir); err != nil || len(all) != 3 {
		t.Fatalf("List = %d (%v), want 3", len(all), err)
	}

	// Each scope resolves only its own bob.
	if got, e := Find(dir, "bob"); e != nil || got != globalBob {
		t.Fatalf("global bob = %+v, %v", got, e)
	}
	if got, e := FindProject(dir, "proj_a", "bob"); e != nil || got != projABob {
		t.Fatalf("proj_a bob = %+v, %v", got, e)
	}
	if got, e := FindProject(dir, "proj_b", "bob"); e != nil || got != projBBob {
		t.Fatalf("proj_b bob = %+v, %v", got, e)
	}
	// Unknown project must not leak another project's or global bob.
	if _, e := FindProject(dir, "proj_c", "bob"); e == nil || e.Code != "unknown_peer" {
		t.Fatalf("proj_c bob = %v, want unknown_peer", e)
	}

	// ListActive returns global + active project only.
	activeA, err := ListActive(dir, "proj_a")
	if err != nil || len(activeA) != 2 || activeA[0] != globalBob || activeA[1] != projABob {
		t.Fatalf("ListActive(proj_a) = %+v, %v", activeA, err)
	}
	activeNone, err := ListActive(dir, "")
	if err != nil || len(activeNone) != 1 || activeNone[0] != globalBob {
		t.Fatalf("ListActive('') = %+v, %v", activeNone, err)
	}

	// Dropping proj_a's bob leaves global and proj_b untouched.
	if err := DropProject(dir, "proj_a", "bob"); err != nil {
		t.Fatal(err)
	}
	if _, e := FindProject(dir, "proj_a", "bob"); e == nil {
		t.Fatal("proj_a bob still present after DropProject")
	}
	if got, e := FindProject(dir, "proj_b", "bob"); e != nil || got != projBBob {
		t.Fatalf("proj_b bob affected: %+v, %v", got, e)
	}
	if got, e := Find(dir, "bob"); e != nil || got != globalBob {
		t.Fatalf("global bob affected: %+v, %v", got, e)
	}
}
