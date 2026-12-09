package api

import (
	"fmt"
	"net/url"
	"strconv"
)

func wouldCreateCycle(getParent func(id string) (string, error), id, newParent string) (bool, error) {
	if id == newParent {
		return true, nil
	}
	if newParent == "" {
		return false, nil
	}
	cur := newParent
	for i := 0; i < 100; i++ {
		p, err := getParent(cur)
		if err != nil {
			return false, err
		}
		if p == id {
			return true, nil
		}
		if p == "" {
			return false, nil
		}
		cur = p
	}
	return false, fmt.Errorf("parent chain too deep")
}

func collectFolderIDs(getChildren func(parent string) ([]string, error), rootID string) ([]string, error) {
	ids := []string{rootID}
	queue := []string{rootID}
	seen := map[string]bool{rootID: true}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		children, err := getChildren(parent)
		if err != nil {
			return nil, err
		}
		for _, c := range children {
			if seen[c] {
				continue
			}
			seen[c] = true
			ids = append(ids, c)
			queue = append(queue, c)
		}
	}
	return ids, nil
}

func parsePagination(q url.Values) (page, pageSize int) {
	page, _ = strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ = strconv.Atoi(q.Get("page_size"))
	if pageSize < 1 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}
	return page, pageSize
}
