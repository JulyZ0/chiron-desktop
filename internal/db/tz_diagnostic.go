package db

import (
	"context"
	"errors"
	"time"
)


func HostTimezoneOffsetSec(at time.Time) int {
	_, offset := at.Zone()
	return offset
}

func timezoneAligned(dbOffsetSec, hostOffsetSec int) bool {
	return dbOffsetSec == hostOffsetSec
}

func SessionTimezoneOffsetSec(ctx context.Context) (int, error) {
	if Pool == nil {
		return 0, errors.New("database pool not initialized")
	}
	var secs int
	err := Pool.QueryRow(ctx,
		`SELECT EXTRACT(EPOCH FROM (now()::timestamp - (now() AT TIME ZONE 'UTC')))::int`,
	).Scan(&secs)
	return secs, err
}

func CheckTimezoneAlignment(ctx context.Context, at time.Time) (dbOffsetSec, hostOffsetSec int, aligned bool, err error) {
	dbOffsetSec, err = SessionTimezoneOffsetSec(ctx)
	if err != nil {
		return 0, 0, false, err
	}
	hostOffsetSec = HostTimezoneOffsetSec(at)
	return dbOffsetSec, hostOffsetSec, timezoneAligned(dbOffsetSec, hostOffsetSec), nil
}
