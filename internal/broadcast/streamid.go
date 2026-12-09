package broadcast

import (
	"strconv"
	"strings"
)

func ParseStreamID(id string) (ms int64, seq int64, ok bool) {
	dash := strings.IndexByte(id, '-')
	if dash <= 0 || dash == len(id)-1 {
		return 0, 0, false
	}
	ms, err := strconv.ParseInt(id[:dash], 10, 64)
	if err != nil || ms < 0 {
		return 0, 0, false
	}
	seq, err = strconv.ParseInt(id[dash+1:], 10, 64)
	if err != nil || seq < 0 {
		return 0, 0, false
	}
	return ms, seq, true
}

func IsNewerStreamID(id, last string) bool {
	if last == "" {
		return true
	}
	idMS, idSeq, idOK := ParseStreamID(id)
	lastMS, lastSeq, lastOK := ParseStreamID(last)
	if !idOK || !lastOK {
		return true
	}
	if idMS != lastMS {
		return idMS > lastMS
	}
	return idSeq > lastSeq
}
