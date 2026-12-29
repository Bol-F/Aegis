package github

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

const (
	// apiVersion is the version whose fields and statuses this package knows.
	apiVersion = "2026-03-10"
	// replyLimit has room for a body of 65,536 characters, the most that GitHub
	// takes, and for everything around it. Escaped, one takes six bytes or more.
	replyLimit = spec.MaxReply
	maxListed  = 100
	maxTitle   = 1 << 10
	maxBody    = 8 << 10
)

// Connector describes the issues of GitHub.
var Connector = spec.Connector{Kind: "github@1", Tools: Tools(), Build: build, ReplyLimit: replyLimit, Page: page}

// page is the path of an issue on the site of GitHub.
func page(issue string) string { return strings.Replace(issue, "#", "/issues/", 1) }

// exchange reads the issues of the listed repositories.
type exchange struct {
	repositories []string
	text         bool
}

func build(settings []byte) (spec.Exchange, error) {
	var in struct {
		// Repositories are the only ones that anyone can read through this target.
		Repositories []string `json:"repositories"`
		// Text adds the title and the start of the body to the answer.
		Text bool `json:"text"`
	}
	if settings == nil || strict.Decode(settings, &in) != nil {
		return nil, errors.New("github@1 needs the setting repositories and takes the setting text")
	}
	if len(in.Repositories) == 0 || len(in.Repositories) > maxListed {
		return nil, errors.New("github@1 needs 1 to 100 repositories")
	}
	e := exchange{text: in.Text}
	for _, name := range in.Repositories {
		name = strings.ToLower(name)
		if !validRepository(name) {
			return nil, errors.New("github@1 takes repositories only as owner/name")
		}
		e.repositories = append(e.repositories, name)
	}
	return e, nil
}

// Lists implements spec.Exchange.
func (e exchange) Lists(tool string, args model.Arguments) bool {
	get, ok := args.(Get)
	name, _, _ := strings.Cut(get.Issue, "#")
	return ok && tool == GetTool && slices.Contains(e.repositories, name)
}

// Request implements spec.Exchange. The path is built from a validated issue.
func (e exchange) Request(in ports.Invocation) (spec.Request, error) {
	get, ok := in.Action.Args.(Get)
	if !ok || !validIssue(get.Issue) || !e.Lists(in.Action.Tool, get) {
		return spec.Request{}, errors.New("the target does not list this repository")
	}
	name, number, _ := strings.Cut(get.Issue, "#")
	return spec.Request{Method: "GET", Path: "/repos/" + name + "/issues/" + number, Header: map[string]string{"X-GitHub-Api-Version": apiVersion}}, nil
}

// Outcome implements spec.Exchange.
func (e exchange) Outcome(in ports.Invocation, reply spec.Reply) ports.Outcome {
	get, ok := in.Action.Args.(Get)
	switch {
	case !ok:
		return spec.Unknown()
	case reply.Status == 200:
		return e.read(get, reply.Body)
	case reply.Throttled || reply.Status == 302 || reply.Status == 307 || reply.Status >= 500:
		// A temporary redirect also asks to try again later, but its address can
		// belong to another repository, so nobody follows it.
		return spec.Failed(model.ReasonTargetUnavailable)
	case slices.Contains([]int{301, 308, 404, 410}, reply.Status):
		// GitHub answers 404 for what does not exist and for what the credential may
		// not read. The issue is also gone from here if it was moved or deleted.
		return spec.Failed(model.ReasonTargetNotFound)
	default:
		return spec.Failed(model.ReasonTargetRejected)
	}
}

// Match the repository path itself, never a suffix in a query or fragment.
// A compatible service can use its own host. Both URLs must agree, and
// neither is used as a destination.
func matchesURLs(repo, issue, name, number string) bool {
	u, err := url.Parse(repo)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(repo, "?#%") || strings.IndexFunc(repo, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
		return false
	}
	path := strings.ToLower(u.Path)
	return (path == "/repos/"+name || path == "/api/v3/repos/"+name) && issue == repo+"/issues/"+number
}

// read accepts only a valid answer about the requested issue.
func (e exchange) read(want Get, data []byte) ports.Outcome {
	invalid := spec.Failed(model.ReasonTargetInvalid)
	var in struct {
		URL         string          `json:"url"`
		Number      *jsontext.Value `json:"number"`
		Repository  *string         `json:"repository_url"`
		State       *string         `json:"state"`
		StateReason *string         `json:"state_reason"`
		Locked      *bool           `json:"locked"`
		UpdatedAt   *string         `json:"updated_at"`
		PullRequest jsontext.Value  `json:"pull_request"`
		Title       *string         `json:"title"`
		Body        *string         `json:"body"`
	}
	if data == nil || json.Unmarshal(data, &in) != nil || in.Number == nil || in.Repository == nil || in.State == nil || in.Locked == nil || in.UpdatedAt == nil || in.Title == nil {
		return invalid
	}
	name, number, _ := strings.Cut(want.Issue, "#")
	updated, err := time.Parse(time.RFC3339, *in.UpdatedAt)
	if err != nil || in.Number.String() != number || !matchesURLs(*in.Repository, in.URL, name, number) || (*in.State != "open" && *in.State != "closed") {
		return invalid
	}
	if in.PullRequest != nil && in.PullRequest.Kind() != 'n' {
		return spec.Failed(model.ReasonTargetNotFound) // GitHub counts pull requests as issues. This tool does not.
	}
	out := map[string]any{"issue": want.Issue, "state": *in.State, "locked": *in.Locked, "updated_at": updated.UTC().Format(time.RFC3339)}
	if r := in.StateReason; r != nil && slices.Contains([]string{"completed", "not_planned", "duplicate", "reopened"}, *r) {
		out["state_reason"] = *r
	}
	if e.text {
		body := ""
		if in.Body != nil {
			body = *in.Body
		}
		out["untrusted_title"], _ = plain(*in.Title, maxTitle)
		out["untrusted_body"], out["untrusted_body_cut"] = plain(body, maxBody)
	}
	return ports.Outcome{Status: ports.OutcomeSucceeded, Reason: model.ReasonCompleted, Result: out}
}

// invisible are the characters that a person does not see on the page. Text in
// them can speak to a program behind the back of every reader.
// The categories that unicode.IsGraphic leaves out are not listed, among them
// characters that no version of Unicode has assigned yet.
var invisible = []*unicode.RangeTable{unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point,
	{R16: []unicode.Range16{{Lo: 0x2800, Hi: 0x2800, Stride: 1}}, R32: []unicode.Range32{{Lo: 0x1D159, Hi: 0x1D159, Stride: 1}}}} // An empty Braille pattern and a note without a head.

// plain returns the start of a text without invisible characters, and whether
// the end is missing.
func plain(text string, limit int) (string, bool) {
	var out strings.Builder
	for _, r := range text {
		if r != '\n' && r != '\t' && (!unicode.IsGraphic(r) || unicode.In(r, invisible...)) {
			continue
		}
		if out.Len()+utf8.RuneLen(r) > limit {
			return out.String(), true
		}
		out.WriteRune(r)
	}
	return out.String(), false
}
