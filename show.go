package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Scene marks the page on which a scene starts.
type Scene struct {
	Act   int    `json:"act"`   // 0 when the show has no acts
	Scene string `json:"scene"` // label, usually a number
	Name  string `json:"name"`  // optional title, e.g. "The Workhouse"
	Page  int    `json:"page"`  // first page of the scene
}

// Show is the per-production data: scene boundaries and per-page messages.
type Show struct {
	Title    string            `json:"title"`
	LastPage int               `json:"lastPage"` // 0 = unknown
	Scenes   []Scene           `json:"scenes"`
	Pages    map[string]string `json:"pages"` // page number -> message for that page
	// Templates for the automatic status line. Empty means the built-in wording.
	LineTemplate string `json:"lineTemplate"`
	NextTemplate string `json:"nextTemplate"`
}

const (
	maxPage      = 9999
	maxScenes    = 500
	maxTextLen   = 300
	maxPageNotes = 2000
)

// Normalize validates the show data and puts it in canonical order.
func (s *Show) Normalize() error {
	s.Title = cleanText(s.Title, 120)
	s.LineTemplate = cleanText(s.LineTemplate, maxTextLen)
	s.NextTemplate = cleanText(s.NextTemplate, maxTextLen)
	if s.LastPage < 0 || s.LastPage > maxPage {
		return fmt.Errorf("last page must be between 0 and %d", maxPage)
	}
	if len(s.Scenes) > maxScenes {
		return fmt.Errorf("too many scenes (limit %d)", maxScenes)
	}
	if s.Scenes == nil {
		s.Scenes = []Scene{}
	}
	seen := map[int]bool{}
	for i := range s.Scenes {
		sc := &s.Scenes[i]
		sc.Scene = cleanText(sc.Scene, 20)
		sc.Name = cleanText(sc.Name, 120)
		if sc.Scene == "" {
			return fmt.Errorf("scene %d has no scene number", i+1)
		}
		if sc.Act < 0 || sc.Act > 99 {
			return fmt.Errorf("scene %q: act must be between 0 and 99", sc.Scene)
		}
		if sc.Page < 1 || sc.Page > maxPage {
			return fmt.Errorf("scene %q: start page must be between 1 and %d", sc.Scene, maxPage)
		}
		if s.LastPage > 0 && sc.Page > s.LastPage {
			return fmt.Errorf("scene %q starts on page %d, after the last page (%d)", sc.Scene, sc.Page, s.LastPage)
		}
		if seen[sc.Page] {
			return fmt.Errorf("two scenes start on page %d", sc.Page)
		}
		seen[sc.Page] = true
	}
	sort.SliceStable(s.Scenes, func(i, j int) bool { return s.Scenes[i].Page < s.Scenes[j].Page })
	if len(s.Pages) > maxPageNotes {
		return fmt.Errorf("too many page messages (limit %d)", maxPageNotes)
	}
	pages := map[string]string{}
	for k, v := range s.Pages {
		n, err := strconv.Atoi(strings.TrimSpace(k))
		if err != nil || n < 1 || n > maxPage {
			return fmt.Errorf("page message has an invalid page number %q", k)
		}
		v = cleanText(v, maxTextLen)
		if v != "" {
			pages[strconv.Itoa(n)] = v
		}
	}
	s.Pages = pages
	return nil
}

// Info is everything the overlay shows about the current position.
type Info struct {
	Page          int    `json:"page"`
	LastPage      int    `json:"lastPage"`
	Title         string `json:"title"`
	HasScene      bool   `json:"hasScene"`
	Act           int    `json:"act"`
	Scene         string `json:"scene"`
	SceneName     string `json:"sceneName"`
	SceneText     string `json:"sceneText"` // "Act 2 · Scene 3 — Name"
	HasNext       bool   `json:"hasNext"`
	NextAct       int    `json:"nextAct"`
	NextScene     string `json:"nextScene"`
	NextSceneName string `json:"nextSceneName"`
	ToNext        int    `json:"toNext"`
	NextText      string `json:"nextText"` // "Scene 4 in 2 pages"
	Line          string `json:"line"`     // the per-page message or automatic status line
	Custom        bool   `json:"custom"`   // Line came from a per-page message
}

// Resolve works out what to show for a page. manualAct and manualScene are
// used only when the show has no scene list.
func (s *Show) Resolve(page, manualAct int, manualScene string) Info {
	in := Info{Page: page, LastPage: s.LastPage, Title: s.Title}
	if len(s.Scenes) == 0 {
		if manualScene != "" {
			in.HasScene, in.Act, in.Scene = true, manualAct, manualScene
		}
	} else {
		// Scenes are sorted by start page; find the last one at or before page.
		i := sort.Search(len(s.Scenes), func(i int) bool { return s.Scenes[i].Page > page }) - 1
		if i >= 0 {
			sc := s.Scenes[i]
			in.HasScene, in.Act, in.Scene, in.SceneName = true, sc.Act, sc.Scene, sc.Name
		}
		if i+1 < len(s.Scenes) {
			nx := s.Scenes[i+1]
			in.HasNext, in.NextAct, in.NextScene, in.NextSceneName = true, nx.Act, nx.Scene, nx.Name
			in.ToNext = nx.Page - page
		}
	}

	if in.HasScene {
		if in.Act > 0 {
			in.SceneText = fmt.Sprintf("Act %d · Scene %s", in.Act, in.Scene)
		} else {
			in.SceneText = "Scene " + in.Scene
		}
		if in.SceneName != "" {
			in.SceneText += " — " + in.SceneName
		}
	}
	if in.HasNext {
		in.NextText = nextLabel(in) + " in " + pagesText(in.ToNext)
	}

	if custom := s.Pages[strconv.Itoa(page)]; custom != "" {
		in.Line, in.Custom = expand(custom, in), true
		return in
	}

	line := s.LineTemplate
	if line == "" {
		switch {
		case in.HasScene && in.Act > 0:
			line = "Page {page}, Scene {scene}, Act {act}."
		case in.HasScene:
			line = "Page {page}, Scene {scene}."
		default:
			line = "Page {page}."
		}
	}
	if in.HasNext {
		next := s.NextTemplate
		if next == "" {
			if in.NextAct > 0 && (!in.HasScene || in.NextAct != in.Act) {
				next = "{toNextWords} to Act {nextAct}, Scene {nextScene}."
			} else {
				next = "{toNextWords} to Scene {nextScene}."
			}
		}
		line += " " + next
	}
	in.Line = expand(line, in)
	return in
}

func nextLabel(in Info) string {
	if in.NextAct > 0 && (!in.HasScene || in.NextAct != in.Act) {
		return fmt.Sprintf("Act %d Scene %s", in.NextAct, in.NextScene)
	}
	return "Scene " + in.NextScene
}

// expand substitutes {placeholders} in a template.
func expand(tpl string, in Info) string {
	toNext, toNextPages, toNextWords := "", "", ""
	if in.HasNext {
		toNext = strconv.Itoa(in.ToNext)
		toNextPages = pagesText(in.ToNext)
		toNextWords = pagesWords(in.ToNext)
	}
	act := ""
	if in.Act > 0 {
		act = strconv.Itoa(in.Act)
	}
	nextAct := ""
	if in.NextAct > 0 {
		nextAct = strconv.Itoa(in.NextAct)
	}
	lastPage := ""
	if in.LastPage > 0 {
		lastPage = strconv.Itoa(in.LastPage)
	}
	r := strings.NewReplacer(
		"{page}", strconv.Itoa(in.Page),
		"{lastPage}", lastPage,
		"{title}", in.Title,
		"{act}", act,
		"{scene}", in.Scene,
		"{sceneName}", in.SceneName,
		"{nextAct}", nextAct,
		"{nextScene}", in.NextScene,
		"{nextSceneName}", in.NextSceneName,
		"{toNext}", toNext,
		"{toNextPages}", toNextPages,
		"{toNextWords}", toNextWords,
	)
	return strings.TrimSpace(r.Replace(tpl))
}

func pagesText(n int) string {
	if n == 1 {
		return "1 page"
	}
	return strconv.Itoa(n) + " pages"
}

var numberWords = []string{"Zero", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten",
	"Eleven", "Twelve", "Thirteen", "Fourteen", "Fifteen", "Sixteen", "Seventeen", "Eighteen", "Nineteen", "Twenty"}

func pagesWords(n int) string {
	w := strconv.Itoa(n)
	if n >= 0 && n < len(numberWords) {
		w = numberWords[n]
	}
	if n == 1 {
		return w + " page"
	}
	return w + " pages"
}

// cleanText trims text, removes control characters and limits its length.
func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}
