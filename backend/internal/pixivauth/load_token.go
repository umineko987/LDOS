package pixivauth

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"
)

// LoadToken reads only the requested account's unexpired credential, using the
// same restricted pickle decoder as migration. Reading never creates a cache.
func LoadToken(ctx context.Context, path, username string) (token string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	path, err = cachePath(path)
	if err != nil {
		return "", err
	}
	db, finish, err := openCacheDB(ctx, path, false)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", ErrCache
	}
	defer func() {
		if e := finish(); e != nil && err == nil {
			token, err = "", ErrCache
		}
	}()
	key := defaultTokenKey
	if username != "" {
		key = refreshPrefix + username
	}
	var raw any
	err = db.QueryRowContext(ctx, `SELECT value FROM data WHERE key=? AND typeof(expires)='integer' AND (expires=0 OR expires>?) AND length(CAST(value AS BLOB))<=?`, key, time.Now().Unix(), maxCacheValueBytes).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrCache
	}
	token, ok := decodeCacheToken(raw)
	if !ok || !validSavedToken(token) {
		return "", ErrToken
	}
	return token, nil
}
