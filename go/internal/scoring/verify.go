package scoring

import (
	"time"
)

// Sample is a release seen before, with the score Radarr/Sonarr gave it in the profile of its movie/series.
type Sample struct {
	Title     string
	Score     int
	Size      *int64
	Languages []string // nil = the release carried no language information
	ProfileID int
}

// Sampler gives random samples of releases already seen by searches (the release database).
type Sampler interface {
	SampleReleases(app string, limit int) []Sample
}

// Verify compares the local scores with the scores Radarr/Sonarr gave to releases seen before, and saves the result.
func (s *Store) Verify(app string, sm Sampler, limit int) (checked, agree int) {
	data := s.Load()
	sn := data.Snap(app)
	if sn == nil {
		return 0, 0
	}
	var examples []Example
	for _, r := range sm.SampleReleases(app, limit) {
		got, ok := LocalScore(sn, app, r.ProfileID, Release{Title: r.Title, Size: r.Size, Languages: r.Languages})
		if !ok {
			continue
		}
		checked++
		if got.Score == r.Score {
			agree++
		} else if len(examples) < 5 {
			t := r.Title
			if len(t) > 90 {
				t = t[:90]
			}
			examples = append(examples, Example{Title: t, Local: got.Score, Arr: r.Score})
		}
	}
	_ = s.Update(func(d *Data) {
		if cur := d.Snap(app); cur != nil {
			cur.Accuracy = &Accuracy{Checked: checked, Agree: agree, At: float64(time.Now().UnixNano()) / 1e9, Examples: examples}
		}
	})
	return checked, agree
}

// Counter says how many movies/series use each quality profile.
type Counter interface {
	ProfileCounts() map[string]map[int]int // app -> profile id -> number of media
}

// AppStatus is what the settings page shows about one application's copy.
type AppStatus struct {
	App         string          `json:"app"`
	Fetched     float64         `json:"fetched"`
	Formats     int             `json:"formats"`
	AllProfiles int             `json:"all_profiles"`
	Hash        string          `json:"hash"`
	Profiles    []ProfileStatus `json:"profiles"`
	Checked     int             `json:"checked"`
	Agree       int             `json:"agree"`
	Examples    []Example       `json:"examples"`
	Trusted     bool            `json:"trusted"`
}

// ProfileStatus is a profile in use, with its negative formats.
type ProfileStatus struct {
	Name      string    `json:"name"`
	Media     int       `json:"media"`
	Min       int       `json:"min"`
	Cutoff    int       `json:"cutoff"`
	Formats   int       `json:"formats"`
	Penalties []Penalty `json:"penalties"`
}

// Penalty is a custom format with a negative score.
type Penalty struct {
	Name    string `json:"name"`
	Score   int    `json:"score"`
	Blocked bool   `json:"blocked"`
}

// Status is everything the settings page shows about the local copy.
type Status struct {
	Apps    []AppStatus `json:"apps"`
	Changes []Change    `json:"changes"`
	Busy    bool        `json:"busy"`
}

// StatusOf builds the status. blockAt is the score at or below which a version is refused as video.
func (s *Store) StatusOf(ct Counter, blockAt int) Status {
	d := s.Load()
	out := Status{Apps: []AppStatus{}, Changes: d.Changes}
	if len(out.Changes) > 15 {
		out.Changes = out.Changes[:15]
	}
	if out.Changes == nil {
		out.Changes = []Change{}
	}
	used := map[string]map[int]int{}
	if ct != nil {
		used = ct.ProfileCounts()
	}
	for _, app := range []string{"radarr", "sonarr"} {
		sn := d.Snap(app)
		if sn == nil {
			continue
		}
		st := AppStatus{App: app, Fetched: sn.Fetched, Formats: len(sn.Formats), AllProfiles: len(sn.Profiles), Hash: sn.Hash,
			Profiles: []ProfileStatus{}, Examples: []Example{}, Trusted: Trusted(sn)}
		if sn.Accuracy != nil {
			st.Checked, st.Agree = sn.Accuracy.Checked, sn.Accuracy.Agree
			if sn.Accuracy.Examples != nil {
				st.Examples = sn.Accuracy.Examples
			}
		}
		names := map[string]string{}
		for _, f := range sn.Formats {
			names[itoa(f.ID)] = f.Name
		}
		for _, p := range sn.Profiles {
			n := used[app][p.ID]
			if n == 0 {
				continue
			}
			ps := ProfileStatus{Name: p.Name, Media: n, Min: p.Min, Cutoff: p.Cutoff, Penalties: []Penalty{}}
			for k, v := range p.Scores {
				if v == 0 {
					continue
				}
				ps.Formats++
				if v < 0 {
					nm := names[k]
					if nm == "" {
						nm = k
					}
					ps.Penalties = append(ps.Penalties, Penalty{Name: nm, Score: v, Blocked: v <= blockAt})
				}
			}
			sortPenalties(ps.Penalties)
			st.Profiles = append(st.Profiles, ps)
		}
		out.Apps = append(out.Apps, st)
	}
	return out
}
