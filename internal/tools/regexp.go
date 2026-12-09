package tools

import "regexp"

// regexpMustCompile 是 regexp.MustCompile 的本地别名。
//
// 单独抽出来是为了让包级正则变量的声明处读起来更整洁。
func regexpMustCompile(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }
