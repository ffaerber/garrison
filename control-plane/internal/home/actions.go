package home

// What a person does through the API is one function each (setDecide,
// takeSnapshot, invite, resetLink, revoke, changeSecret, changeModels),
// which refuses with a refusal: its status and its words.

import (
	"errors"
	"net/http"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/models"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/storage"
)

// refusal is an action refused, in the person's words, with the HTTP
// status that says why.
type refusal struct {
	status int
	msg    string
}

func (r refusal) Error() string { return r.msg }

// statusOf is the HTTP status of an action's error: a refusal's own; 403
// for what the person may not do; 400 for what cannot be; else 503, as
// something behind the dashboard failed.
func statusOf(err error) int {
	var r refusal
	switch {
	case errors.As(err, &r):
		return r.status
	case errors.Is(err, secrets.ErrForbidden), errors.Is(err, changes.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, secrets.ErrInvalid), errors.Is(err, models.ErrInvalidProvider), errors.Is(err, storage.ErrRefused):
		return http.StatusBadRequest
	}
	return http.StatusServiceUnavailable
}
