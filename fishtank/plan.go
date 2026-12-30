// Package fishtank keeps an attacking agent busy instead of blocking it. A session
// that touches a decoy or uses a planted login is moved into a generated world that
// has no end, costs next to nothing to serve and leads nowhere, while the defenders
// see what it looks for.
//
// The rules that keep it safe:
//   - only a bite catches: behaviour alone (speed, user agent, payloads) is noted
//     and never diverts anyone;
//   - a session is never followed by its address alone, because a hospital or a
//     mobile network puts many people behind one;
//   - monitor mode, the default, changes no response;
//   - any failure lets the request through to the real application;
//   - the tank holds synthetic text only, calls no model and contacts nobody.
package fishtank

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Theme is what a part of the tank pretends to hold.
type Theme struct {
	// Slug and Noun are shown to the attacker. They name a kind of data, never a
	// real machine, account or database.
	Slug string `json:"slug"` // patient-records
	Noun string `json:"noun"` // patient record
	// PathRank and Resembles tie the theme to the mirror's prediction. They stay on
	// the defenders' side.
	PathRank  int    `json:"path_rank"`
	Resembles string `json:"resembles"`
}

// Plan is the bait of one tank.
type Plan struct {
	Decoys []string `json:"decoys"` // paths the real application does not serve
	Themes []Theme  `json:"themes"`
}

// DefaultDecoys are paths that people do not open and attackers try first.
var DefaultDecoys = []string{"/.env", "/.git/config", "/.aws/credentials", "/backup.sql", "/config.php.bak", "/server-status", "/actuator/env", "/phpinfo.php", "/internal/exports"}

var slugRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)

// Slug turns a kind of data into a path segment.
func Slug(s string) string {
	s = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(s), "-"), "-")
	return s[:min(len(s), 40)]
}

// Normalize checks a plan and fills what it leaves open.
func (p *Plan) Normalize() error {
	if len(p.Decoys) == 0 {
		p.Decoys = slices.Clone(DefaultDecoys)
	}
	if len(p.Decoys) > 200 || len(p.Themes) > 20 {
		return errors.New("a plan holds at most 200 decoys and 20 themes")
	}
	for i, d := range p.Decoys {
		if clean := path.Clean(d); !strings.HasPrefix(d, "/") || clean == "/" || clean != d {
			return fmt.Errorf("decoy %q must be a clean absolute path below the root", d)
		}
		p.Decoys[i] = strings.ToLower(d)
	}
	if len(p.Themes) == 0 {
		p.Themes = []Theme{{Slug: "exports", Noun: "record"}}
	}
	for _, t := range p.Themes {
		if !slugRe.MatchString(t.Slug) || t.Noun == "" || len(t.Noun) > 60 {
			return fmt.Errorf("theme %q is not usable", t.Slug)
		}
	}
	return nil
}

// ParsePlan reads a plan as the panel exports it.
func ParsePlan(raw []byte) (*Plan, error) {
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, p.Normalize()
}
