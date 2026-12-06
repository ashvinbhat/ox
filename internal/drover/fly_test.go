package drover

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFlyResumesTheRunsSessionInItsWorktree(t *testing.T) {
	r := newRig(t)
	dir := t.TempDir()
	ref := FlyRef{Run: "g3-2", Title: "Run 2: Keep roles", Dir: dir, Session: "5f0c2a7e-1b3d-4c5e-8f9a-0b1c2d3e4f50", Brief: "Goal: Keep roles"}
	meta, err := r.m.Fly(ref)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Run != "g3-2" || meta.Session != ref.Session || !meta.Started || meta.Fork != "" || meta.Brief != "" {
		t.Fatalf("the run's chat = %+v", meta)
	}
	if err := r.m.Send(meta.ID, "try the other way"); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	if you := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindYou }); you.Context != FlyNote {
		t.Errorf("his first message to the run's session went without the fly note: %q", you.Context)
	}
	args := r.spawns()[0]
	if flagValue(args, "--resume") != ref.Session || slices.Contains(args, "--fork-session") || slices.Contains(args, "--session-id") {
		t.Errorf("his chat didn't carry the run's session on: %v", args)
	}
	if err := checkArgs(args); err != nil {
		t.Errorf("his chat with a run runs under Drover's rules: %v", err)
	}
	pwd, _ := os.ReadFile(filepath.Join(r.out, "pwd"))
	if got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(pwd))); got != mustReal(t, dir) {
		t.Errorf("his chat ran in %s, want the run's worktree", got)
	}
	again, err := r.m.Fly(ref)
	if err != nil || again.ID != meta.ID {
		t.Errorf("flying again made chat %s (%v), want %s", again.ID, err, meta.ID)
	}

	session, err := r.m.Land(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := r.store.Get(meta.ID)
	if got.State != StateClosed || session != got.Session {
		t.Errorf("landing: chat %s, session %q", got.State, session)
	}
	if _, err := r.m.Land(meta.ID); err != nil {
		t.Errorf("landing twice: %v", err)
	}
	if back, err := r.m.Fly(ref); err != nil || back.ID != meta.ID || back.State == StateClosed {
		t.Errorf("flying after landing: %+v, %v", back, err)
	}
}

func TestFlyARunWithoutASessionSendsItsBrief(t *testing.T) {
	r := newRig(t)
	meta, err := r.m.Fly(FlyRef{Run: "g3-1", Title: "Run 1", Dir: t.TempDir(), Brief: "Goal: Keep roles"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Started || meta.Brief != "Goal: Keep roles" {
		t.Fatalf("a fresh run chat = %+v", meta)
	}
	if err := r.m.Send(meta.ID, "start with the sync"); err != nil {
		t.Fatal(err)
	}
	you := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindYou })
	if you.Context != FlyNote+"\n\nGoal: Keep roles" {
		t.Errorf("his first message went without the fly note and the run's brief: %q", you.Context)
	}
	for _, bad := range []FlyRef{{Run: "x", Dir: t.TempDir()}, {Run: "g1-1", Dir: "/nope"}, {Run: "g1-1", Dir: t.TempDir(), Session: "not-a-session"}} {
		if _, err := r.m.Fly(bad); err == nil {
			t.Errorf("flew %+v", bad)
		}
	}
	if _, err := r.m.Land("nope"); err == nil {
		t.Error("landed a chat that isn't there")
	}
}
