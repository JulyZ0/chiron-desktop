package scoop

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JulyZ0/chiron-desktop/internal/id"
)

// PGBucketStore 是 BucketStore 的 Postgres 实现，对应 scoop_buckets。
type PGBucketStore struct {
	Pool *pgxpool.Pool
}

// NewPGBucketStore 构造 bucket 存储。
func NewPGBucketStore(pool *pgxpool.Pool) *PGBucketStore {
	return &PGBucketStore{Pool: pool}
}

func (s *PGBucketStore) Buckets(ctx context.Context) ([]Bucket, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, name, url, commit_sha, pinned, enabled, updated_at
		FROM scoop_buckets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bucket
	for rows.Next() {
		var bucket Bucket
		if err := rows.Scan(&bucket.ID, &bucket.Name, &bucket.URL, &bucket.CommitSHA,
			&bucket.Pinned, &bucket.Enabled, &bucket.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, bucket)
	}
	return out, rows.Err()
}

func (s *PGBucketStore) UpsertBucket(ctx context.Context, bucket Bucket) error {
	if bucket.ID == "" {
		rowID, err := id.UUID()
		if err != nil {
			return err
		}
		bucket.ID = rowID
	}
	if bucket.UpdatedAt.IsZero() {
		bucket.UpdatedAt = time.Now()
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO scoop_buckets (id, name, url, commit_sha, pinned, enabled, updated_at)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (name) DO UPDATE SET
			url=EXCLUDED.url,
			commit_sha=EXCLUDED.commit_sha,
			pinned=EXCLUDED.pinned,
			enabled=EXCLUDED.enabled,
			updated_at=EXCLUDED.updated_at`,
		bucket.ID, bucket.Name, bucket.URL, bucket.CommitSHA,
		bucket.Pinned, bucket.Enabled, bucket.UpdatedAt)
	return err
}

func (s *PGBucketStore) DeleteBucket(ctx context.Context, name string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM scoop_buckets WHERE name=$1`, name)
	return err
}
