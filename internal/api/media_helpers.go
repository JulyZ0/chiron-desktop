package api

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
)

// maxMediaTagsBytes 对应 media_assets.tags 的列宽（varchar(255)）。
// 超长直接写库会 500，所以在拼接阶段就按字节裁掉多余部分。
const maxMediaTagsBytes = 255

// joinMediaTags 把标签列表拼成入库格式：逗号分隔、去空、去重、**不含逗号**。
//
// 读侧（List）永远是 `strings.Split(tags, ",")`，所以写侧必须是字符串；
// 这也是修 `SET tags = $1` 传 []string 报 encoding plan 的那一处。
func joinMediaTags(tags []string) string {
	seen := make(map[string]struct{}, len(tags))
	clean := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || strings.Contains(tag, ",") {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		clean = append(clean, tag)
	}
	out := strings.Join(clean, ",")
	if len(out) > maxMediaTagsBytes {
		out = textlimit.Bytes(out, maxMediaTagsBytes)
		// 截断点可能落在某个标签中间：退到最后一个完整标签。
		if i := strings.LastIndex(out, ","); i > 0 {
			out = out[:i]
		}
	}
	return out
}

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
