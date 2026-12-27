package main

import "testing"

func testShow(t *testing.T) Show {
	t.Helper()
	s := Show{
		Title: "Oliver!", LastPage: 40,
		Scenes: []Scene{
			{Act: 2, Scene: "3", Name: "Thieves' Kitchen", Page: 12},
			{Act: 1, Scene: "1", Page: 1},
			{Act: 1, Scene: "2", Page: 5},
			{Act: 2, Scene: "4", Page: 16},
		},
		Pages: map[string]string{"15": "Quick change SL. {toNextPages} to go", " 20 ": "Finale", "21": "  "},
	}
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestResolveLines(t *testing.T) {
	s := testShow(t)
	for page, want := range map[int]string{
		1:  "Page 1, Scene 1, Act 1. Four pages to Scene 2.",
		4:  "Page 4, Scene 1, Act 1. One page to Scene 2.",
		5:  "Page 5, Scene 2, Act 1. Seven pages to Act 2, Scene 3.",
		14: "Page 14, Scene 3, Act 2. Two pages to Scene 4.",
		15: "Quick change SL. 1 page to go",
		16: "Page 16, Scene 4, Act 2.",
		20: "Finale",
		21: "Page 21, Scene 4, Act 2.",
	} {
		if got := s.Resolve(page, 0, "").Line; got != want {
			t.Errorf("page %d: got %q, want %q", page, got, want)
		}
	}
	in := s.Resolve(14, 0, "")
	if in.SceneText != "Act 2 · Scene 3 — Thieves' Kitchen" || in.NextText != "Scene 4 in 2 pages" {
		t.Errorf("scene %q next %q", in.SceneText, in.NextText)
	}
	if got := s.Resolve(5, 0, "").NextText; got != "Act 2 Scene 3 in 7 pages" {
		t.Errorf("next text across acts: %q", got)
	}
}

func TestResolveWithoutScenes(t *testing.T) {
	var s Show
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if got := s.Resolve(9, 0, "").Line; got != "Page 9." {
		t.Errorf("got %q", got)
	}
	if got := s.Resolve(9, 2, "3").Line; got != "Page 9, Scene 3, Act 2." {
		t.Errorf("manual scene: got %q", got)
	}
	if got := s.Resolve(9, 0, "3").Line; got != "Page 9, Scene 3." {
		t.Errorf("manual scene without act: got %q", got)
	}
}

func TestResolveBeforeFirstScene(t *testing.T) {
	s := Show{Scenes: []Scene{{Act: 1, Scene: "1", Page: 3}}}
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if got := s.Resolve(1, 0, "").Line; got != "Page 1. Two pages to Act 1, Scene 1." {
		t.Errorf("got %q", got)
	}
}

func TestCustomTemplates(t *testing.T) {
	s := Show{LineTemplate: "p{page}/{lastPage} s{scene}", NextTemplate: "({toNext} to {nextSceneName})", LastPage: 9,
		Scenes: []Scene{{Scene: "A", Page: 1}, {Scene: "B", Name: "End", Page: 4}}}
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if got := s.Resolve(2, 0, "").Line; got != "p2/9 sA (2 to End)" {
		t.Errorf("got %q", got)
	}
}

func TestShowValidation(t *testing.T) {
	bad := []Show{
		{LastPage: -1},
		{Scenes: []Scene{{Scene: "", Page: 1}}},
		{Scenes: []Scene{{Scene: "1", Page: 0}}},
		{Scenes: []Scene{{Scene: "1", Page: 3}, {Scene: "2", Page: 3}}},
		{LastPage: 10, Scenes: []Scene{{Scene: "1", Page: 11}}},
		{Pages: map[string]string{"abc": "x"}},
		{Pages: map[string]string{"0": "x"}},
	}
	for i, s := range bad {
		if err := s.Normalize(); err == nil {
			t.Errorf("case %d: expected an error", i)
		}
	}
}
