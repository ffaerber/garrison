// Package gitserver is Garrison's own Git server (docs/git.md): bare repos
// on disk, served over HTTPS to git, and an API of its own for the control
// plane's parts, which use it through Client. What is not in the repos
// themselves (accounts, units, rights, changes and their reviews, checks,
// builds) is kept in an embedded database beside them, so a snapshot of
// the dataset holds both as they were together.
package gitserver

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Level is what an account may do in a repo.
type Level int

const (
	None  Level = iota
	Read        // clone, read files and changes
	Write       // push branches, propose and review changes
	Admin       // merge where rules allow, change the repo's settings
)

func (l Level) String() string {
	return [...]string{"none", "read", "write", "admin"}[l]
}

// ParseLevel reads "read", "write" or "admin".
func ParseLevel(s string) (Level, error) {
	switch s {
	case "read":
		return Read, nil
	case "write":
		return Write, nil
	case "admin":
		return Admin, nil
	case "", "none":
		return None, nil
	}
	return None, fmt.Errorf("%w: level %q", ErrInvalid, s)
}

func (l Level) MarshalText() ([]byte, error) { return []byte(l.String()), nil }

func (l *Level) UnmarshalText(b []byte) error {
	v, err := ParseLevel(string(b))
	*l = v
	return err
}

// Account is a person, an agent, or a unit's build account.
type Account struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"` // person, agent, build
	Email    string `json:"email,omitempty"`
	FullName string `json:"full_name,omitempty"`
	Root     bool   `json:"root,omitempty"` // a root admin: admin of every unit
	// Reader reads every repo and pulls every image: the cluster's
	// account for pulling apps' images.
	Reader bool `json:"reader,omitempty"`
	// Locked: the account may do nothing, by token or acted as; an
	// agent's whose agent is gone, or a person's switched off.
	Locked  bool      `json:"locked,omitempty"`
	Created time.Time `json:"created"`
}

// Account kinds.
const (
	KindPerson = "person"
	KindAgent  = "agent"
	KindBuild  = "build"
	// KindService is an account of a part of the platform, e.g. the
	// one the cluster pulls images with (Reader).
	KindService = "service"
)

// Token lets an account use git and the registry over HTTPS.
type Token struct {
	ID      int64     `json:"id"`
	Account string    `json:"account"`
	Name    string    `json:"name"`
	Hash    string    `json:"-"`
	Last4   string    `json:"last4"`
	Created time.Time `json:"created"`
	// Expires is when it stops working; nil: never.
	Expires *time.Time `json:"expires,omitempty"`
	// RepoIDs make it a limited token, for these repos alone (limited.go);
	// Repos are their names as it was made.
	RepoIDs []int64  `json:"repo_ids,omitempty"`
	Repos   []string `json:"repos,omitempty"`
}

// Unit is an organisation of people: its admins and members, and further
// accounts with a level in all its repos (its build account, say).
type Unit struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Admins      []string         `json:"admins"`
	Members     []string         `json:"members"`
	Access      map[string]Level `json:"access,omitempty"`
	Created     time.Time        `json:"created"`
}

// Rule is how a branch changes.
type Rule struct {
	Branch string `json:"branch"`
	// Push are the accounts that may push to it directly; everyone else
	// changes it only by merging a change.
	Push []string `json:"push"`
	// Approvals is how many approvals a change needs, from Approvers
	// (roles: "admins", "members"; or account names).
	Approvals int      `json:"approvals"`
	Approvers []string `json:"approvers,omitempty"`
	// Mergers may merge (roles or accounts); empty: whoever may write.
	Mergers []string `json:"mergers,omitempty"`
	// Checks must have passed on the change's head.
	Checks []string `json:"checks,omitempty"`
	// Build: where the repo has a build for the change, it must have passed.
	Build bool `json:"build,omitempty"`
	// Review: a change pushed from outside is merged by itself only once an
	// agent read it and found nothing serious (ReviewContext).
	Review bool `json:"review,omitempty"`
	// Rejections block a merge while a reviewer asks for changes.
	Rejections bool `json:"rejections,omitempty"`
	// Stale approvals, of an older head, do not count.
	DismissStale bool `json:"dismiss_stale,omitempty"`
}

// Repo is a repository of a unit.
type Repo struct {
	ID          int64            `json:"id"`
	Unit        string           `json:"unit"`
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Private     bool             `json:"private"`
	Archived    bool             `json:"archived,omitempty"`
	Access      map[string]Level `json:"access,omitempty"` // accounts with a level here, e.g. agents' grants
	Rules       []Rule           `json:"rules,omitempty"`
	Mirrors     []Mirror         `json:"mirrors,omitempty"`
	// KeepBranches: a merge keeps the change's branch.
	KeepBranches bool      `json:"keep_branches,omitempty"`
	Created      time.Time `json:"created"`
	NextChange   int64     `json:"next_change"`
	// Pushers are who pushed to each branch since it was made: a change
	// names only who opened it, and anyone who may write adds to it.
	Pushers map[string][]string `json:"pushers,omitempty"`
	// Outside are the branches someone pushed to from outside (Caller.outside).
	Outside map[string]bool `json:"outside,omitempty"`
}

// Mirror is a copy of a repo elsewhere, pushed after every push.
type Mirror struct {
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	// LastError is the last push's error, "" after one that worked.
	LastError string `json:"last_error,omitempty"`
}

// Full is the repo's unit/name.
func (r *Repo) Full() string { return r.Unit + "/" + r.Name }

// Rule is the rule of branch, if any.
func (r *Repo) Rule(branch string) *Rule {
	for i := range r.Rules {
		if r.Rules[i].Branch == branch {
			return &r.Rules[i]
		}
	}
	return nil
}

// Change is a pull request: a branch proposed for merging into another.
type Change struct {
	Repo    int64  `json:"-"`
	Number  int64  `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body,omitempty"`
	Author  string `json:"author"`
	Head    string `json:"head"`
	Base    string `json:"base"`
	HeadSHA string `json:"head_sha"`
	BaseSHA string `json:"base_sha"` // where base was when the change last moved
	State   string `json:"state"`    // open, closed, merged
	// Outside: commits of it were pushed from outside Garrison.
	Outside bool `json:"outside,omitempty"`
	// Via is the limited token it was proposed with: a program of its
	// author's (limited.go).
	Via string `json:"via,omitempty"`
	// Auto: it is merged as soon as it may be, for who asked for that.
	Auto      *Auto      `json:"auto,omitempty"`
	Merged    *Merge     `json:"merged,omitempty"`
	Reviews   []Review   `json:"reviews,omitempty"`
	Comments  []Comment  `json:"comments,omitempty"`
	Created   time.Time  `json:"created"`
	Updated   time.Time  `json:"updated"`
	Closed    *time.Time `json:"closed,omitempty"`
	Labels    []string   `json:"labels,omitempty"`
	Assignees []string   `json:"assignees,omitempty"`
}

// Auto is who has a change merged when it is green, and since when. A
// commit someone else adds to its branch ends it.
type Auto struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
	// Anyway is the commit they have merged though its review holds it back:
	// they asked for it knowing what it says.
	Anyway string `json:"anyway,omitempty"`
}

// Change states.
const (
	Open   = "open"
	Closed = "closed"
	Merged = "merged"
)

// Merge is how a change was merged.
type Merge struct {
	By     string    `json:"by"`
	Commit string    `json:"commit"`
	At     time.Time `json:"at"`
}

// Review is an approval, a request for changes, or a comment on a change.
type Review struct {
	ID     int64     `json:"id"`
	Author string    `json:"author"`
	State  string    `json:"state"` // approved, changes, comment
	Body   string    `json:"body,omitempty"`
	Commit string    `json:"commit"` // the head it was given on
	At     time.Time `json:"at"`
	// Counts: whether the author could approve when they gave it.
	Counts    bool `json:"counts"`
	Dismissed bool `json:"dismissed,omitempty"`
}

// Review states.
const (
	Approved   = "approved"
	Rejected   = "changes"
	Commented  = "comment"
	reviewKind = "review"
)

// Comment is a note on a change.
type Comment struct {
	ID     int64     `json:"id"`
	Author string    `json:"author"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}

// Check is a commit's status in one context, such as garrison/approval.
type Check struct {
	Context     string    `json:"context"`
	State       string    `json:"state"` // pending, success, failure, error
	Description string    `json:"description,omitempty"`
	URL         string    `json:"url,omitempty"`
	By          string    `json:"by"`
	At          time.Time `json:"at"`
}

// Check states.
const (
	Pending = "pending"
	Success = "success"
	Failure = "failure"
	Errored = "error"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrExists    = errors.New("already exists")
	ErrInvalid   = errors.New("invalid")
	ErrForbidden = errors.New("forbidden")
	ErrConflict  = errors.New("conflict")
)

// Buckets of the database.
var (
	bAccounts = []byte("accounts")
	bTokens   = []byte("tokens")   // by hash
	bUnits    = []byte("units")    // by name
	bRepos    = []byte("repos")    // by id
	bRepoName = []byte("reponame") // unit/name -> id
	bChanges  = []byte("changes")  // repo id, number
	bChecks   = []byte("checks")   // repo id, sha, context
	bBuilds   = []byte("builds")   // by id
	bSeq      = []byte("seq")
)

// Store is the database.
type Store struct{ db *bolt.DB }

// OpenStore opens or makes the database at path.
func OpenStore(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bAccounts, bTokens, bUnits, bRepos, bRepoName, bChanges, bChecks, bBuilds, bSeq} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Tx is one transaction: everything in it happens, or nothing.
type Tx struct{ tx *bolt.Tx }

// View reads in a transaction.
func (s *Store) View(f func(*Tx) error) error {
	return s.db.View(func(tx *bolt.Tx) error { return f(&Tx{tx}) })
}

// Update changes in a transaction.
func (s *Store) Update(f func(*Tx) error) error {
	return s.db.Update(func(tx *bolt.Tx) error { return f(&Tx{tx}) })
}

func key(parts ...string) []byte { return []byte(strings.Join(parts, "\x00")) }

func idKey(id int64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, uint64(id))
	return b
}

func (t *Tx) get(bucket, k []byte, v any) error {
	data := t.tx.Bucket(bucket).Get(k)
	if data == nil {
		return ErrNotFound
	}
	return json.Unmarshal(data, v)
}

func (t *Tx) put(bucket, k []byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return t.tx.Bucket(bucket).Put(k, data)
}

func (t *Tx) del(bucket, k []byte) error { return t.tx.Bucket(bucket).Delete(k) }

// each calls f with every value under prefix, in key order, until it
// returns an error.
func each[T any](t *Tx, bucket, prefix []byte, f func(k []byte, v *T) error) error {
	c := t.tx.Bucket(bucket).Cursor()
	for k, data := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, data = c.Next() {
		var v T
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		if err := f(k, &v); err != nil {
			return err
		}
	}
	return nil
}

// next is the next number of the sequence name.
func (t *Tx) next(name string) (int64, error) {
	b := t.tx.Bucket(bSeq)
	n := int64(0)
	if v := b.Get([]byte(name)); v != nil {
		n = int64(binary.BigEndian.Uint64(v))
	}
	n++
	return n, b.Put([]byte(name), idKey(n))
}

// lower: names are unique whatever their case, as people type them.
func lower(s string) string { return strings.ToLower(s) }

// Account reads an account.
func (t *Tx) Account(name string) (*Account, error) {
	var a Account
	if err := t.get(bAccounts, key(lower(name)), &a); err != nil {
		return nil, fmt.Errorf("account %s: %w", name, err)
	}
	return &a, nil
}

// PutAccount makes or changes an account.
func (t *Tx) PutAccount(a *Account) error {
	if a.Created.IsZero() {
		a.Created = time.Now().UTC()
	}
	return t.put(bAccounts, key(lower(a.Name)), a)
}

// Accounts lists every account.
func (t *Tx) Accounts() ([]Account, error) {
	var out []Account
	err := each(t, bAccounts, nil, func(_ []byte, a *Account) error { out = append(out, *a); return nil })
	return out, err
}

// DeleteAccount removes an account and its tokens.
func (t *Tx) DeleteAccount(name string) error {
	var hashes [][]byte
	each(t, bTokens, nil, func(k []byte, tok *Token) error {
		if strings.EqualFold(tok.Account, name) {
			hashes = append(hashes, append([]byte(nil), k...))
		}
		return nil
	})
	for _, h := range hashes {
		if err := t.del(bTokens, h); err != nil {
			return err
		}
	}
	return t.del(bAccounts, key(lower(name)))
}

// PutToken stores a token by its hash.
func (t *Tx) PutToken(tok *Token) error {
	if tok.ID == 0 {
		id, err := t.next("token")
		if err != nil {
			return err
		}
		tok.ID = id
	}
	if tok.Created.IsZero() {
		tok.Created = time.Now().UTC()
	}
	data, err := json.Marshal(struct {
		Token
		Hash string `json:"hash"`
	}{*tok, tok.Hash})
	if err != nil {
		return err
	}
	return t.tx.Bucket(bTokens).Put([]byte(tok.Hash), data)
}

func decodeToken(data []byte) (*Token, error) {
	var v struct {
		Token
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	v.Token.Hash = v.Hash
	return &v.Token, nil
}

// TokenByHash finds a token.
func (t *Tx) TokenByHash(hash string) (*Token, error) {
	data := t.tx.Bucket(bTokens).Get([]byte(hash))
	if data == nil {
		return nil, ErrNotFound
	}
	return decodeToken(data)
}

// Tokens lists an account's tokens.
func (t *Tx) Tokens(account string) ([]Token, error) {
	var out []Token
	c := t.tx.Bucket(bTokens).Cursor()
	for k, data := c.First(); k != nil; k, data = c.Next() {
		tok, err := decodeToken(data)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(tok.Account, account) {
			out = append(out, *tok)
		}
	}
	return out, nil
}

// DeleteToken removes an account's token by its ID.
func (t *Tx) DeleteToken(account string, id int64) error {
	c := t.tx.Bucket(bTokens).Cursor()
	for k, data := c.First(); k != nil; k, data = c.Next() {
		tok, err := decodeToken(data)
		if err != nil {
			return err
		}
		if tok.ID == id && strings.EqualFold(tok.Account, account) {
			return c.Delete()
		}
	}
	return ErrNotFound
}

// Unit reads a unit.
func (t *Tx) Unit(name string) (*Unit, error) {
	var u Unit
	if err := t.get(bUnits, key(lower(name)), &u); err != nil {
		return nil, fmt.Errorf("unit %s: %w", name, err)
	}
	return &u, nil
}

// PutUnit makes or changes a unit.
func (t *Tx) PutUnit(u *Unit) error {
	if u.Created.IsZero() {
		u.Created = time.Now().UTC()
	}
	if u.Admins == nil {
		u.Admins = []string{}
	}
	if u.Members == nil {
		u.Members = []string{}
	}
	return t.put(bUnits, key(lower(u.Name)), u)
}

// Units lists every unit.
func (t *Tx) Units() ([]Unit, error) {
	var out []Unit
	err := each(t, bUnits, nil, func(_ []byte, u *Unit) error { out = append(out, *u); return nil })
	return out, err
}

// DeleteUnit removes a unit, which must have no repos.
func (t *Tx) DeleteUnit(name string) error {
	repos, err := t.Repos(name)
	if err != nil {
		return err
	}
	if len(repos) > 0 {
		return fmt.Errorf("%w: unit %s still has repos", ErrConflict, name)
	}
	return t.del(bUnits, key(lower(name)))
}

// Repo reads a repo by unit and name.
func (t *Tx) Repo(unit, name string) (*Repo, error) {
	id := t.tx.Bucket(bRepoName).Get(key(lower(unit), lower(name)))
	if id == nil {
		return nil, fmt.Errorf("repo %s/%s: %w", unit, name, ErrNotFound)
	}
	var r Repo
	if err := t.get(bRepos, id, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// RepoByID reads a repo by its ID.
func (t *Tx) RepoByID(id int64) (*Repo, error) {
	var r Repo
	if err := t.get(bRepos, idKey(id), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// PutRepo makes or changes a repo; a new one gets its ID.
func (t *Tx) PutRepo(r *Repo) error {
	if r.ID == 0 {
		if _, err := t.Repo(r.Unit, r.Name); err == nil {
			return fmt.Errorf("repo %s: %w", r.Full(), ErrExists)
		}
		id, err := t.next("repo")
		if err != nil {
			return err
		}
		r.ID, r.Created = id, time.Now().UTC()
	}
	if err := t.tx.Bucket(bRepoName).Put(key(lower(r.Unit), lower(r.Name)), idKey(r.ID)); err != nil {
		return err
	}
	return t.put(bRepos, idKey(r.ID), r)
}

// MoveRepo gives a repo a new unit and name.
func (t *Tx) MoveRepo(r *Repo, unit, name string) error {
	if _, err := t.Repo(unit, name); err == nil {
		return fmt.Errorf("repo %s/%s: %w", unit, name, ErrExists)
	}
	if err := t.del(bRepoName, key(lower(r.Unit), lower(r.Name))); err != nil {
		return err
	}
	r.Unit, r.Name = unit, name
	return t.PutRepo(r)
}

// DeleteRepo removes a repo and what belongs to it.
func (t *Tx) DeleteRepo(r *Repo) error {
	if err := t.del(bRepoName, key(lower(r.Unit), lower(r.Name))); err != nil {
		return err
	}
	for _, b := range [][]byte{bChanges, bChecks} {
		c := t.tx.Bucket(b).Cursor()
		prefix := idKey(r.ID)
		for k, _ := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, _ = c.Seek(prefix) {
			if err := c.Delete(); err != nil {
				return err
			}
		}
	}
	return t.del(bRepos, idKey(r.ID))
}

// Repos lists a unit's repos ("": every repo).
func (t *Tx) Repos(unit string) ([]Repo, error) {
	var out []Repo
	err := each(t, bRepos, nil, func(_ []byte, r *Repo) error {
		if unit == "" || strings.EqualFold(r.Unit, unit) {
			out = append(out, *r)
		}
		return nil
	})
	return out, err
}

func changeKey(repo, number int64) []byte { return append(idKey(repo), idKey(number)...) }

// Change reads a change.
func (t *Tx) Change(repo, number int64) (*Change, error) {
	var c Change
	if err := t.get(bChanges, changeKey(repo, number), &c); err != nil {
		return nil, fmt.Errorf("change #%d: %w", number, err)
	}
	c.Repo = repo
	return &c, nil
}

// PutChange stores a change; a new one (Number 0) gets the repo's next number.
func (t *Tx) PutChange(r *Repo, c *Change) error {
	if c.Number == 0 {
		r.NextChange++
		c.Number = r.NextChange
		if err := t.put(bRepos, idKey(r.ID), r); err != nil {
			return err
		}
		c.Created = time.Now().UTC()
	}
	c.Repo = r.ID
	c.Updated = time.Now().UTC()
	return t.put(bChanges, changeKey(r.ID, c.Number), c)
}

// Changes lists a repo's changes, newest first.
func (t *Tx) Changes(repo int64) ([]Change, error) {
	var out []Change
	err := each(t, bChanges, idKey(repo), func(_ []byte, c *Change) error {
		c.Repo = repo
		out = append([]Change{*c}, out...)
		return nil
	})
	return out, err
}

func checkKey(repo int64, sha, context string) []byte {
	return append(idKey(repo), key(sha, context)...)
}

// PutCheck sets a commit's status in a context.
func (t *Tx) PutCheck(repo int64, sha string, c *Check) error {
	if c.At.IsZero() {
		c.At = time.Now().UTC()
	}
	return t.put(bChecks, checkKey(repo, sha, c.Context), c)
}

// Checks lists a commit's statuses.
func (t *Tx) Checks(repo int64, sha string) ([]Check, error) {
	var out []Check
	err := each(t, bChecks, append(idKey(repo), key(sha, "")...), func(_ []byte, c *Check) error {
		out = append(out, *c)
		return nil
	})
	return out, err
}

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
