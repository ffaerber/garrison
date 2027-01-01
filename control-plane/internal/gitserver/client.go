package gitserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client is how the control plane's parts use the Git server: as the
// platform, or acting as an account with As.
type Client struct {
	URL        string // e.g. http://git:3000
	ServiceKey string
	HTTP       *http.Client
	as         string
}

// As is the client acting as account: the server checks that account's
// rights. "" is the platform itself.
func (c *Client) As(account string) *Client {
	cp := *c
	cp.as = account
	return &cp
}

// Error is an answer the server refused, with its status and why.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

// Is lets errors.Is match the package's errors by status.
func (e *Error) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.Status == http.StatusNotFound
	case ErrForbidden:
		return e.Status == http.StatusForbidden || e.Status == http.StatusUnauthorized
	case ErrConflict, ErrExists:
		return e.Status == http.StatusConflict
	case ErrInvalid:
		return e.Status == http.StatusBadRequest
	}
	return false
}

func (c *Client) req(ctx context.Context, method, path string, body any) (*http.Response, error) {
	if body == nil {
		return c.reqBody(ctx, method, path, "", nil)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return c.reqBody(ctx, method, path, "application/json", b)
}

func (c *Client) reqBody(ctx context.Context, method, path, contentType string, body []byte) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.URL, "/")+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.ServiceKey)
	if c.as != "" {
		req.Header.Set("X-Garrison-As", c.as)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var e struct {
			Message string `json:"message"`
		}
		msg := strings.TrimSpace(string(data))
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			msg = e.Message
		}
		return nil, &Error{Status: resp.StatusCode, Message: msg}
	}
	return resp, nil
}

// do sends a request and decodes the JSON answer into out, if given.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.req(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func esc(s string) string { return url.PathEscape(s) }

func escPath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func repoPath(unit, repo string) string { return "/v1/repos/" + esc(unit) + "/" + esc(repo) }

func withRef(ref string) string {
	if ref == "" {
		return ""
	}
	return "?ref=" + url.QueryEscape(ref)
}

// ---- accounts ----

func (c *Client) Account(ctx context.Context, name string) (*Account, error) {
	var a Account
	return &a, c.do(ctx, "GET", "/v1/accounts/"+esc(name), nil, &a)
}

func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	var out []Account
	return out, c.do(ctx, "GET", "/v1/accounts", nil, &out)
}

func (c *Client) PutAccount(ctx context.Context, name string, in AccountIn) (*Account, error) {
	var a Account
	return &a, c.do(ctx, "PUT", "/v1/accounts/"+esc(name), in, &a)
}

func (c *Client) DeleteAccount(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/accounts/"+esc(name), nil, nil)
}

func (c *Client) MakeToken(ctx context.Context, account, name string) (*TokenOut, error) {
	return c.MakeTokenIn(ctx, account, TokenIn{Name: name})
}

// MakeTokenIn is MakeToken for a token that ends, or is limited.
func (c *Client) MakeTokenIn(ctx context.Context, account string, in TokenIn) (*TokenOut, error) {
	var t TokenOut
	return &t, c.do(ctx, "POST", "/v1/accounts/"+esc(account)+"/tokens", in, &t)
}

func (c *Client) Tokens(ctx context.Context, account string) ([]Token, error) {
	var out []Token
	return out, c.do(ctx, "GET", "/v1/accounts/"+esc(account)+"/tokens", nil, &out)
}

func (c *Client) DeleteToken(ctx context.Context, account string, id int64) error {
	return c.do(ctx, "DELETE", fmt.Sprintf("/v1/accounts/%s/tokens/%d", esc(account), id), nil, nil)
}

// ---- units ----

func (c *Client) Units(ctx context.Context) ([]UnitOut, error) {
	var out []UnitOut
	return out, c.do(ctx, "GET", "/v1/units", nil, &out)
}

func (c *Client) Unit(ctx context.Context, name string) (*UnitOut, error) {
	var u UnitOut
	return &u, c.do(ctx, "GET", "/v1/units/"+esc(name), nil, &u)
}

func (c *Client) PutUnit(ctx context.Context, name string, in UnitIn) (*Unit, error) {
	var u Unit
	return &u, c.do(ctx, "PUT", "/v1/units/"+esc(name), in, &u)
}

func (c *Client) DeleteUnit(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/units/"+esc(name), nil, nil)
}

// ---- repos ----

func (c *Client) Repos(ctx context.Context, unit string) ([]RepoOut, error) {
	var out []RepoOut
	return out, c.do(ctx, "GET", "/v1/units/"+esc(unit)+"/repos", nil, &out)
}

func (c *Client) Repo(ctx context.Context, unit, repo string) (*RepoOut, error) {
	var r RepoOut
	return &r, c.do(ctx, "GET", repoPath(unit, repo), nil, &r)
}

// PutRepo makes the repo, or changes what in sets.
func (c *Client) PutRepo(ctx context.Context, unit, repo string, in RepoIn) (*RepoOut, error) {
	var r RepoOut
	return &r, c.do(ctx, "PUT", repoPath(unit, repo), in, &r)
}

func (c *Client) DeleteRepo(ctx context.Context, unit, repo string) error {
	return c.do(ctx, "DELETE", repoPath(unit, repo), nil, nil)
}

func (c *Client) MoveRepo(ctx context.Context, unit, repo, toUnit, toName string) (*RepoOut, error) {
	var r RepoOut
	return &r, c.do(ctx, "POST", repoPath(unit, repo)+"/move", MoveIn{Unit: toUnit, Name: toName}, &r)
}

func (c *Client) PutMirrors(ctx context.Context, unit, repo string, mirrors []Mirror) error {
	if mirrors == nil {
		mirrors = []Mirror{}
	}
	return c.do(ctx, "PUT", repoPath(unit, repo)+"/mirrors", mirrors, nil)
}

// ---- files ----

// File reads a file, or lists a folder, at ref ("": main).
func (c *Client) File(ctx context.Context, unit, repo, path, ref string) (*FileOut, error) {
	var f FileOut
	return &f, c.do(ctx, "GET", repoPath(unit, repo)+"/files/"+escPath(path)+withRef(ref), nil, &f)
}

// Read reads a file's content at ref ("": main).
func (c *Client) Read(ctx context.Context, unit, repo, path, ref string) ([]byte, error) {
	resp, err := c.req(ctx, "GET", repoPath(unit, repo)+"/raw/"+escPath(path)+withRef(ref), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

// Tree lists every file at ref.
func (c *Client) Tree(ctx context.Context, unit, repo, ref string) ([]Entry, error) {
	var out []Entry
	return out, c.do(ctx, "GET", repoPath(unit, repo)+"/tree"+withRef(ref), nil, &out)
}

// Commit makes a commit.
func (c *Client) Commit(ctx context.Context, unit, repo string, in CommitIn) (*CommitOut, error) {
	var out CommitOut
	return &out, c.do(ctx, "POST", repoPath(unit, repo)+"/commits", in, &out)
}

// Commits lists up to limit commits at ref, those changing path if given.
func (c *Client) Commits(ctx context.Context, unit, repo, ref, path string, limit int) ([]CommitInfo, error) {
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	if path != "" {
		q.Set("path", path)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []CommitInfo
	return out, c.do(ctx, "GET", repoPath(unit, repo)+"/commits?"+q.Encode(), nil, &out)
}

func (c *Client) Branches(ctx context.Context, unit, repo string) ([]BranchOut, error) {
	var out []BranchOut
	return out, c.do(ctx, "GET", repoPath(unit, repo)+"/branches", nil, &out)
}

func (c *Client) MakeBranch(ctx context.Context, unit, repo, name, from string) (*BranchOut, error) {
	var out BranchOut
	return &out, c.do(ctx, "POST", repoPath(unit, repo)+"/branches", BranchIn{Name: name, From: from}, &out)
}

func (c *Client) DeleteBranch(ctx context.Context, unit, repo, name string) error {
	return c.do(ctx, "DELETE", repoPath(unit, repo)+"/branches/"+escPath(name), nil, nil)
}

func (c *Client) MakeTag(ctx context.Context, unit, repo, name, ref string) error {
	return c.do(ctx, "POST", repoPath(unit, repo)+"/tags", TagIn{Name: name, Ref: ref}, nil)
}

// MakeRelease tags ref as name with notes, an annotated tag.
func (c *Client) MakeRelease(ctx context.Context, unit, repo, name, ref, notes string) error {
	return c.do(ctx, "POST", repoPath(unit, repo)+"/tags", TagIn{Name: name, Ref: ref, Message: notes}, nil)
}

// Tags lists a repo's tags, newest first.
func (c *Client) Tags(ctx context.Context, unit, repo string) ([]TagInfo, error) {
	var out []TagInfo
	return out, c.do(ctx, "GET", repoPath(unit, repo)+"/tags", nil, &out)
}

func (c *Client) Compare(ctx context.Context, unit, repo, base, head string) (*CompareOut, error) {
	var out CompareOut
	return &out, c.do(ctx, "GET", repoPath(unit, repo)+"/compare?base="+url.QueryEscape(base)+"&head="+url.QueryEscape(head), nil, &out)
}

// ---- changes ----

func (c *Client) OpenChange(ctx context.Context, unit, repo string, in ChangeIn) (*ChangeOut, error) {
	var out ChangeOut
	return &out, c.do(ctx, "POST", repoPath(unit, repo)+"/changes", in, &out)
}

// ChangeQuery filters a repo's changes.
type ChangeQuery struct {
	State  string // open (default), closed, merged, all
	Head   string
	Base   string
	Status bool // with whether each may merge, which costs more
}

func (c *Client) Changes(ctx context.Context, unit, repo string, q ChangeQuery) ([]ChangeOut, error) {
	v := url.Values{}
	if q.State != "" {
		v.Set("state", q.State)
	}
	if q.Head != "" {
		v.Set("head", q.Head)
	}
	if q.Base != "" {
		v.Set("base", q.Base)
	}
	if q.Status {
		v.Set("status", "1")
	}
	var out []ChangeOut
	return out, c.do(ctx, "GET", repoPath(unit, repo)+"/changes?"+v.Encode(), nil, &out)
}

func (c *Client) Change(ctx context.Context, unit, repo string, n int64) (*ChangeOut, error) {
	var out ChangeOut
	return &out, c.do(ctx, "GET", fmt.Sprintf("%s/changes/%d", repoPath(unit, repo), n), nil, &out)
}

func (c *Client) EditChange(ctx context.Context, unit, repo string, n int64, in ChangeEdit) (*ChangeOut, error) {
	var out ChangeOut
	return &out, c.do(ctx, "PATCH", fmt.Sprintf("%s/changes/%d", repoPath(unit, repo), n), in, &out)
}

// CloseChange closes a change without merging it.
func (c *Client) CloseChange(ctx context.Context, unit, repo string, n int64) error {
	st := Closed
	_, err := c.EditChange(ctx, unit, repo, n, ChangeEdit{State: &st})
	return err
}

func (c *Client) Diff(ctx context.Context, unit, repo string, n int64) (string, error) {
	resp, err := c.req(ctx, "GET", fmt.Sprintf("%s/changes/%d/diff", repoPath(unit, repo), n), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return string(b), err
}

func (c *Client) ChangeFiles(ctx context.Context, unit, repo string, n int64) ([]ChangedFile, error) {
	var out []ChangedFile
	return out, c.do(ctx, "GET", fmt.Sprintf("%s/changes/%d/files", repoPath(unit, repo), n), nil, &out)
}

func (c *Client) Review(ctx context.Context, unit, repo string, n int64, in ReviewIn) (*Review, error) {
	var out Review
	return &out, c.do(ctx, "POST", fmt.Sprintf("%s/changes/%d/reviews", repoPath(unit, repo), n), in, &out)
}

func (c *Client) Comment(ctx context.Context, unit, repo string, n int64, body string) (*Comment, error) {
	var out Comment
	return &out, c.do(ctx, "POST", fmt.Sprintf("%s/changes/%d/comments", repoPath(unit, repo), n), CommentIn{Body: body}, &out)
}

// Merge merges a change now; the error says why it cannot.
func (c *Client) Merge(ctx context.Context, unit, repo string, n int64, in MergeIn) (*ChangeOut, error) {
	var out ChangeOut
	return &out, c.do(ctx, "POST", fmt.Sprintf("%s/changes/%d/merge", repoPath(unit, repo), n), in, &out)
}

// ---- checks ----

// OpenChanges lists the open changes of every repo the client's account
// may read, newest first.
func (c *Client) OpenChanges(ctx context.Context, limit int) ([]ChangeOut, error) {
	var out []ChangeOut
	return out, c.do(ctx, "GET", fmt.Sprintf("/v1/changes?limit=%d", limit), nil, &out)
}

// UpdateChange merges a change's base into its branch.
func (c *Client) UpdateChange(ctx context.Context, unit, repo string, n int64) (*ChangeOut, error) {
	var out ChangeOut
	return &out, c.do(ctx, "POST", fmt.Sprintf("%s/changes/%d/update", repoPath(unit, repo), n), struct{}{}, &out)
}

func (c *Client) Checks(ctx context.Context, unit, repo, sha string) ([]Check, error) {
	var out []Check
	return out, c.do(ctx, "GET", repoPath(unit, repo)+"/checks/"+esc(sha), nil, &out)
}

func (c *Client) SetCheck(ctx context.Context, unit, repo, sha string, in CheckIn) error {
	return c.do(ctx, "POST", repoPath(unit, repo)+"/checks/"+esc(sha), in, nil)
}

// ---- builds ----

// StartBuild records a build of sha and gives the token its steps use.
func (c *Client) StartBuild(ctx context.Context, unit, repo string, in BuildIn) (*BuildOut, error) {
	var out BuildOut
	return &out, c.do(ctx, "POST", repoPath(unit, repo)+"/builds", in, &out)
}

func (c *Client) Builds(ctx context.Context, unit, repo string) ([]Build, error) {
	var out []Build
	return out, c.do(ctx, "GET", repoPath(unit, repo)+"/builds", nil, &out)
}

func (c *Client) Build(ctx context.Context, id int64) (*BuildOut, error) {
	var out BuildOut
	return &out, c.do(ctx, "GET", fmt.Sprintf("/v1/builds/%d", id), nil, &out)
}

func (c *Client) EditBuild(ctx context.Context, id int64, in BuildEdit) error {
	return c.do(ctx, "PATCH", fmt.Sprintf("/v1/builds/%d", id), in, nil)
}

// BuildStream is GET /v1/builds/{id}/stream from the log's byte from on:
// the build as it runs, as Server-Sent Events, until it ends or ctx does.
// The caller closes it.
func (c *Client) BuildStream(ctx context.Context, id, from int64) (io.ReadCloser, error) {
	hc := *c
	hc.HTTP = &http.Client{} // no timeout: the stream stays open
	if c.HTTP != nil && c.HTTP.Transport != nil {
		hc.HTTP.Transport = c.HTTP.Transport
	}
	resp, err := hc.req(ctx, "GET", fmt.Sprintf("/v1/builds/%d/stream?from=%d", id, from), nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// AppendLog adds output to a build's log.
func (c *Client) AppendLog(ctx context.Context, id int64, data []byte) error {
	resp, err := c.reqBody(ctx, "POST", fmt.Sprintf("/v1/builds/%d/log", id), "text/plain", data)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *Client) Log(ctx context.Context, id int64) (string, error) {
	resp, err := c.req(ctx, "GET", fmt.Sprintf("/v1/builds/%d/log", id), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

// ---- events ----

// Events calls on with every event from after since (below 0: every
// event the server still keeps), as the server's Server-Sent Events, until
// ctx ends or the stream ends; it returns the last event's ID, to go on
// from.
func (c *Client) Events(ctx context.Context, since int64, on func(Event)) (int64, error) {
	hc := *c
	hc.HTTP = &http.Client{} // no timeout: the stream stays open
	if c.HTTP != nil && c.HTTP.Transport != nil {
		hc.HTTP.Transport = c.HTTP.Transport
	}
	resp, err := hc.req(ctx, "GET", fmt.Sprintf("/v1/events?since=%d", since), nil)
	if err != nil {
		return since, err
	}
	defer resp.Body.Close()
	err = readSSE(resp.Body, func(id, data string) {
		var e Event
		if json.Unmarshal([]byte(data), &e) != nil {
			return
		}
		since = e.ID
		on(e)
	})
	if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return since, err
	}
	if ctx.Err() != nil {
		return since, ctx.Err()
	}
	return since, io.ErrUnexpectedEOF // the server ended it: go on from since
}

// readSSE reads a stream of Server-Sent Events from r and calls on with
// each event's id and data (its data lines joined by newlines); comments
// and retry are skipped.
func readSSE(r io.Reader, on func(id, data string)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<16), 8<<20)
	var id string
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if len(data) > 0 {
				on(id, strings.Join(data, "\n"))
			}
			data = data[:0]
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			id = value
		case "data":
			data = append(data, value)
		}
	}
	return sc.Err()
}
