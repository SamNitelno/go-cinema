package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

type film struct {
	ID                             int
	Title, Genre, Description, Art string
	Duration, Age                  int
	Shows                          []screening
}

type hall struct {
	ID, Rows, Columns int
	Name              string
}

type screening struct {
	ID, Price int
	Film      film
	Hall      hall
	Start     time.Time
	Sold      int
}

type ticket struct {
	ID, Seat, Price int
	Row, Column     int
}

type staffUser struct{ Name, Role string }

type formError string

func (e formError) Error() string { return string(e) }

const showQuery = `
	SELECT s.id, s.starts, s.price, f.id, f.title, f.genre, f.description,
	       f.duration, f.age, f.art, h.id, h.name, h.rows, h.columns,
	       (SELECT COUNT(*) FROM tickets WHERE screening_id = s.id)
	FROM screenings s JOIN films f ON f.id = s.film_id JOIN halls h ON h.id = s.hall_id`

func scanShow(row interface{ Scan(...any) error }) (screening, error) {
	var s screening
	var unix int64
	err := row.Scan(&s.ID, &unix, &s.Price, &s.Film.ID, &s.Film.Title, &s.Film.Genre,
		&s.Film.Description, &s.Film.Duration, &s.Film.Age, &s.Film.Art,
		&s.Hall.ID, &s.Hall.Name, &s.Hall.Rows, &s.Hall.Columns, &s.Sold)
	s.Start = time.Unix(unix, 0).In(cinemaZone)
	return s, err
}

func (a *app) upcoming(ctx context.Context) ([]screening, error) {
	rows, err := a.db.QueryContext(ctx, showQuery+` WHERE s.starts > ? ORDER BY s.starts, s.id`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var shows []screening
	for rows.Next() {
		s, err := scanShow(rows)
		if err != nil {
			return nil, err
		}
		shows = append(shows, s)
	}
	return shows, rows.Err()
}

func (a *app) reserved(ctx context.Context, id int) (map[int]bool, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT seat FROM tickets WHERE screening_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	taken := make(map[int]bool)
	for rows.Next() {
		var number int
		if err := rows.Scan(&number); err != nil {
			return nil, err
		}
		taken[number] = true
	}
	return taken, rows.Err()
}

func (a *app) sell(ctx context.Context, id int, seats []int, cashier string) (int64, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	show, err := scanShow(tx.QueryRowContext(ctx, showQuery+` WHERE s.id = ?`, id))
	if err != nil {
		return 0, err
	}
	now := time.Now()
	if !show.Start.After(now) {
		return 0, formError("Сеанс уже начался. Выберите другой сеанс.")
	}
	if len(seats) == 0 {
		return 0, formError("Выберите места на схеме зала.")
	}
	seen := make(map[int]bool, len(seats))
	for _, seat := range seats {
		if seat < 1 || seat > show.Hall.Rows*show.Hall.Columns || seen[seat] {
			return 0, formError("Проверьте выбранные места на схеме зала.")
		}
		seen[seat] = true
	}

	var first int64
	for _, seat := range seats {
		result, err := tx.ExecContext(ctx, `INSERT INTO tickets (screening_id, seat, price, cashier, sold)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (screening_id, seat) DO NOTHING`, id, seat, show.Price, cashier, now.Unix())
		if err != nil {
			return 0, err
		}
		if err := requireOne(result, "Одно из выбранных мест уже продано. Проверьте схему зала."); err != nil {
			return 0, err
		}
		number, err := result.LastInsertId()
		if err != nil {
			return 0, err
		}
		if first == 0 {
			first = number
			continue
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ticket_batch_members (ticket_id, first_ticket_id) VALUES (?, ?)`, number, first)
		if err != nil {
			return 0, err
		}
	}
	return first, tx.Commit()
}

func (a *app) batchMembers(ctx context.Context, firstID, screeningID int, cashier string) ([]ticket, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT t.id, t.seat, t.price FROM tickets t
		JOIN ticket_batch_members b ON b.ticket_id = t.id
		WHERE b.first_ticket_id = ? AND t.screening_id = ? AND t.cashier = ? ORDER BY t.seat`,
		firstID, screeningID, cashier)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tickets []ticket
	for rows.Next() {
		var t ticket
		if err := rows.Scan(&t.ID, &t.Seat, &t.Price); err != nil {
			return nil, err
		}
		tickets = append(tickets, t)
	}
	return tickets, rows.Err()
}

func (a *app) saveShow(ctx context.Context, s screening) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if s.Start.Unix() <= now {
		return formError("Укажите будущее время сеанса.")
	}

	var duration int
	err = tx.QueryRowContext(ctx, `SELECT duration FROM films WHERE id = ?`, s.Film.ID).Scan(&duration)
	if errors.Is(err, sql.ErrNoRows) {
		return formError("Выберите фильм из списка.")
	}
	if err != nil {
		return err
	}
	var exists bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM halls WHERE id = ?)`, s.Hall.ID).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return formError("Выберите зал из списка.")
	}
	end := s.Start.Add(time.Duration(duration) * time.Minute)
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM screenings
		WHERE hall_id = ? AND id != ? AND starts < ? AND ends > ?)`,
		s.Hall.ID, s.ID, end.Unix(), s.Start.Unix()).Scan(&exists)
	if err != nil {
		return err
	}
	if exists {
		return formError("Зал уже занят в это время.")
	}

	if s.ID == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO screenings (film_id, hall_id, starts, ends, price)
			VALUES (?, ?, ?, ?, ?)`, s.Film.ID, s.Hall.ID, s.Start.Unix(), end.Unix(), s.Price)
	} else {
		var result sql.Result
		result, err = tx.ExecContext(ctx, `UPDATE screenings SET film_id = ?, hall_id = ?, starts = ?, ends = ?, price = ?
			WHERE id = ? AND starts > ? AND NOT EXISTS (SELECT 1 FROM tickets WHERE screening_id = ?)`,
			s.Film.ID, s.Hall.ID, s.Start.Unix(), end.Unix(), s.Price, s.ID, now, s.ID)
		if err == nil {
			err = requireOne(result, "Редактировать можно будущий сеанс без проданных билетов.")
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func requireOne(result sql.Result, message string) error {
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return formError(message)
	}
	return err
}

func (a *app) catalogue(ctx context.Context) ([]film, []hall, error) {
	filmRows, err := a.db.QueryContext(ctx, `SELECT id, title FROM films ORDER BY title`)
	if err != nil {
		return nil, nil, err
	}
	var films []film
	for filmRows.Next() {
		var f film
		if err := filmRows.Scan(&f.ID, &f.Title); err != nil {
			filmRows.Close()
			return nil, nil, err
		}
		films = append(films, f)
	}
	filmRows.Close()
	if err := filmRows.Err(); err != nil {
		return nil, nil, err
	}
	hallRows, err := a.db.QueryContext(ctx, `SELECT id, name FROM halls ORDER BY name`)
	if err != nil {
		return nil, nil, err
	}
	defer hallRows.Close()
	var halls []hall
	for hallRows.Next() {
		var h hall
		if err := hallRows.Scan(&h.ID, &h.Name); err != nil {
			return nil, nil, err
		}
		halls = append(halls, h)
	}
	return films, halls, hallRows.Err()
}

func passwordHash(password string, salt []byte) []byte {
	// The fixed parameters are shared by account creation and verification.
	hash, _ := pbkdf2.Key(sha256.New, password, salt, 600_000, 32)
	return hash
}

func (a *app) authenticate(ctx context.Context, username, password string) (staffUser, error) {
	u := staffUser{Name: username}
	var salt, expected []byte
	err := a.db.QueryRowContext(ctx, `SELECT salt, password_hash, role FROM staff WHERE username = ?`, username).
		Scan(&salt, &expected, &u.Role)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return staffUser{}, err
	}
	if subtle.ConstantTimeCompare(passwordHash(password, salt), expected) != 1 {
		return staffUser{}, formError("Проверьте логин и пароль.")
	}
	return u, nil
}

func newSessionToken() string {
	var random [32]byte
	rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

func sessionDigest(token string) []byte {
	hash := sha256.Sum256([]byte(token))
	return hash[:]
}

func (a *app) seed(ctx context.Context) error {
	var data struct {
		Films []film
		Halls []hall
		Shows []struct{ Film, Hall, Day, Hours, Price int }
	}
	if err := json.Unmarshal(demoData, &data); err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, entry := range []struct{ username, password, role string }{
		{"admin", "AdminDemo2026!", "admin"},
		{"cashier", "CashierDemo2026!", "cashier"},
	} {
		var salt [16]byte
		rand.Read(salt[:])
		if _, err := tx.ExecContext(ctx, `INSERT INTO staff VALUES (?, ?, ?, ?)
			ON CONFLICT (username) DO NOTHING`, entry.username, salt[:], passwordHash(entry.password, salt[:]), entry.role); err != nil {
			return err
		}
	}
	for i := range data.Films {
		f := &data.Films[i]
		_, err := tx.ExecContext(ctx, `INSERT INTO films (title, genre, description, duration, age, art)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (title) DO NOTHING`, f.Title, f.Genre, f.Description, f.Duration, f.Age, f.Art)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT id, duration FROM films WHERE title = ?`, f.Title).Scan(&f.ID, &f.Duration)
		if err != nil {
			return err
		}
	}
	for i := range data.Halls {
		h := &data.Halls[i]
		_, err := tx.ExecContext(ctx, `INSERT INTO halls (name, rows, columns)
			VALUES (?, ?, ?) ON CONFLICT (name) DO NOTHING`, h.Name, h.Rows, h.Columns)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT id FROM halls WHERE name = ?`, h.Name).Scan(&h.ID)
		if err != nil {
			return err
		}
	}
	now := time.Now().In(cinemaZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, cinemaZone)
	for day := range 7 {
		date := today.AddDate(0, 0, day)
		var hasSchedule bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM screenings WHERE starts >= ? AND starts < ?)`,
			date.Unix(), date.AddDate(0, 0, 1).Unix()).Scan(&hasSchedule)
		if err != nil {
			return err
		}
		if hasSchedule {
			continue
		}
		for _, sample := range data.Shows {
			at := date.Add(time.Duration(17+sample.Hours) * time.Hour)
			if sample.Day != day%2 || !at.After(now) {
				continue
			}
			f := data.Films[sample.Film]
			h := data.Halls[sample.Hall]
			end := at.Add(time.Duration(f.Duration) * time.Minute)
			_, err := tx.ExecContext(ctx, `INSERT INTO screenings (film_id, hall_id, starts, ends, price)
				SELECT ?, ?, ?, ?, ? WHERE NOT EXISTS (
					SELECT 1 FROM screenings WHERE hall_id = ? AND starts < ? AND ends > ?
				)`, f.ID, h.ID, at.Unix(), end.Unix(), sample.Price, h.ID, end.Unix(), at.Unix())
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
