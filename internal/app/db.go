package app

import (
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"net/url"
)

func OpenDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_cache_size=-4096")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, username TEXT UNIQUE NOT NULL, password BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS sessions(token TEXT PRIMARY KEY,user_id INTEGER NOT NULL REFERENCES users(id),expires INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS subscriptions(endpoint TEXT PRIMARY KEY,user_id INTEGER NOT NULL REFERENCES users(id),body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS observations(id TEXT PRIMARY KEY,user_id INTEGER NOT NULL REFERENCES users(id),body TEXT NOT NULL,status TEXT NOT NULL,next INTEGER NOT NULL,end_at INTEGER NOT NULL);
 DROP INDEX IF EXISTS one_active;
 CREATE INDEX IF NOT EXISTS user_observations ON observations(user_id,status);
 CREATE INDEX IF NOT EXISTS due_observations ON observations(status,next);
 CREATE TABLE IF NOT EXISTS stop_mapping(id INTEGER PRIMARY KEY,uuid TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS route_cache(id TEXT PRIMARY KEY,body TEXT NOT NULL,saved INTEGER NOT NULL);
 `)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
