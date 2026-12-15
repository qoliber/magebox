package worktree

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// SearchIndexes returns the names of the indexes starting with prefix_ on the
// search engine listening on the given local port.
func SearchIndexes(port int, prefix string) ([]string, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/_cat/indices/%s_*?h=index", port, prefix))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search engine returned %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(body)), nil
}

// RemoveSearchIndexes deletes every index starting with prefix_ and returns
// how many it removed.
func RemoveSearchIndexes(port int, prefix string) (int, error) {
	indexes, err := SearchIndexes(port, prefix)
	if err != nil {
		return 0, err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	removed := 0
	for _, idx := range indexes {
		req, err := http.NewRequest(http.MethodDelete, fmt.Sprintf("http://127.0.0.1:%d/%s", port, idx), nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			removed++
		}
	}
	return removed, nil
}
