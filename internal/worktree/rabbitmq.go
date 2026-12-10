package worktree

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// RabbitMQ manages virtual hosts through the RabbitMQ management API, so each
// worktree gets its own queues instead of sharing the main project's.
type RabbitMQ struct {
	BaseURL  string // e.g. http://127.0.0.1:15672
	User     string
	Password string
	Client   *http.Client
}

func (r *RabbitMQ) do(method, path string, body []byte) (int, error) {
	req, err := http.NewRequest(method, r.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.SetBasicAuth(r.User, r.Password)
	req.Header.Set("Content-Type", "application/json")
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// EnsureVhost creates vhost unless it exists and gives the user full
// permissions on it. It reports whether the vhost was created.
func (r *RabbitMQ) EnsureVhost(vhost string) (bool, error) {
	path := "/api/vhosts/" + url.PathEscape(vhost)
	status, err := r.do(http.MethodGet, path, nil)
	if err != nil {
		return false, err
	}
	created := false
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		if status, err = r.do(http.MethodPut, path, nil); err != nil {
			return false, err
		}
		if status != http.StatusCreated && status != http.StatusNoContent {
			return false, fmt.Errorf("creating vhost %s: RabbitMQ returned %d", vhost, status)
		}
		created = true
	default:
		return false, fmt.Errorf("checking vhost %s: RabbitMQ returned %d", vhost, status)
	}

	perm := []byte(`{"configure":".*","write":".*","read":".*"}`)
	status, err = r.do(http.MethodPut, "/api/permissions/"+url.PathEscape(vhost)+"/"+url.PathEscape(r.User), perm)
	if err != nil {
		return created, err
	}
	if status != http.StatusCreated && status != http.StatusNoContent {
		return created, fmt.Errorf("setting permissions on vhost %s: RabbitMQ returned %d", vhost, status)
	}
	return created, nil
}

// DeleteVhost removes vhost with its queues. It reports whether it existed.
func (r *RabbitMQ) DeleteVhost(vhost string) (bool, error) {
	status, err := r.do(http.MethodDelete, "/api/vhosts/"+url.PathEscape(vhost), nil)
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusNoContent, http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, fmt.Errorf("deleting vhost %s: RabbitMQ returned %d", vhost, status)
}
