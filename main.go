package main

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	_ "modernc.org/sqlite"
)

//go:embed templates/*.html static/*
var assets embed.FS

//go:embed schema.sql
var schema string

//go:embed demo.json
var demoData []byte

var cinemaZone = func() *time.Location {
	location, err := time.LoadLocation("Asia/Tomsk")
	if err != nil {
		panic(err)
	}
	return location
}()

var months = []string{"января", "февраля", "марта", "апреля", "мая", "июня",
	"июля", "августа", "сентября", "октября", "ноября", "декабря"}

func dayLabel(t time.Time) string {
	return fmt.Sprintf("%d %s", t.Day(), months[t.Month()-1])
}

func dateTime(t time.Time) string { return dayLabel(t) + ", " + t.Format("15:04") }

type app struct {
	db   *sql.DB
	tmpl *template.Template
}

type dateTab struct{ ISO, Label string }
type seatCell struct {
	ID, Number      int
	Taken, Selected bool
}
type seatRow struct {
	Number int
	Seats  []seatCell
}

type page struct {
	Title, Section, Error, Date, Notice string
	User                                staffUser
	Dates                               []dateTab
	Films                               []film
	Halls                               []hall
	Shows                               []screening
	Show                                screening
	SeatRows                            []seatRow
	Selling, Started                    bool
	Free                                int
	Tickets                             []ticket
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP address")
	dbFile := flag.String("db", "cinema.sqlite3", "SQLite file")
	seed := flag.Bool("seed", false, "populate demo data and exit")
	flag.Parse()
	db, err := sql.Open("sqlite", "file:"+*dbFile+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		log.Fatal(err)
	}

	a := &app{db: db}
	if *seed {
		if err := a.seed(context.Background()); err != nil {
			log.Fatal(err)
		}
		log.Print("Демоданные готовы.")
		return
	}
	a.tmpl = template.Must(template.New("base").Funcs(template.FuncMap{
		"dayLabel": dayLabel,
		"dateTime": dateTime,
		"art": func(s string) string {
			switch s {
			case "orbit", "lighthouse", "summer":
				return "/static/" + s + ".webp"
			default:
				return "/static/hero.webp"
			}
		},
	}).ParseFS(assets, "templates/*.html"))
	server := &http.Server{Addr: *addr, Handler: a.routes(), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("Кинотеатр «Кадр» — http://%s", *addr)
	log.Fatal(server.ListenAndServe())
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", a.home)
	mux.HandleFunc("GET /sessions/{id}", a.seats)
	mux.HandleFunc("POST /sessions/{id}/sell", a.sellTicket)
	mux.HandleFunc("GET /tickets/{id}", func(w http.ResponseWriter, r *http.Request) { a.receipt(w, r, false) })
	mux.HandleFunc("GET /tickets/{id}/batch", func(w http.ResponseWriter, r *http.Request) { a.receipt(w, r, true) })
	mux.HandleFunc("GET /login", a.loginForm)
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("POST /logout", a.logout)
	mux.HandleFunc("GET /staff", a.staff)
	mux.HandleFunc("POST /staff/film", a.addFilm)
	mux.HandleFunc("POST /staff/hall", a.addHall)
	mux.HandleFunc("POST /staff/session", a.schedule)
	mux.HandleFunc("POST /staff/session/{id}/delete", a.deleteShow)
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		}
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	}))
}

func (a *app) current(r *http.Request) staffUser {
	cookie, err := r.Cookie("kadr_session")
	if err != nil {
		return staffUser{}
	}
	var u staffUser
	err = a.db.QueryRowContext(r.Context(), `SELECT s.username, s.role FROM login_sessions l
		JOIN staff s ON s.username = l.username WHERE l.token_hash = ? AND l.expires > ?`,
		sessionDigest(cookie.Value), time.Now().Unix()).Scan(&u.Name, &u.Role)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Print(err)
	}
	return u
}

func (a *app) requireRole(w http.ResponseWriter, r *http.Request, role string) (staffUser, bool) {
	u := a.current(r)
	if u.Role != role {
		http.Error(w, "Недостаточно прав для этого действия.", http.StatusForbidden)
		return u, false
	}
	return u, true
}

func fail(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Страница не найдена.", http.StatusNotFound)
		return
	}
	log.Print(err)
	http.Error(w, "Не удалось выполнить запрос. Попробуйте ещё раз.", http.StatusInternalServerError)
}

func (a *app) render(w http.ResponseWriter, status int, p page) {
	var body bytes.Buffer
	if err := a.tmpl.ExecuteTemplate(&body, "base", p); err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = body.WriteTo(w)
}

func number(raw string) int {
	value, _ := strconv.Atoi(raw)
	return value
}

func (a *app) home(w http.ResponseWriter, r *http.Request) {
	shows, err := a.upcoming(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	p := page{Title: "Афиша", Section: "home", User: a.current(r), Date: r.URL.Query().Get("date")}
	if _, err := time.Parse(time.DateOnly, p.Date); err != nil {
		p.Date = ""
	}
	filmIndex := make(map[int]int)
	var lastDate string
	for _, s := range shows {
		date := s.Start.Format(time.DateOnly)
		if date != lastDate {
			p.Dates = append(p.Dates, dateTab{date, dayLabel(s.Start)})
			lastDate = date
		}
		if p.Date != "" && date != p.Date {
			continue
		}
		index, exists := filmIndex[s.Film.ID]
		if !exists {
			index = len(p.Films)
			filmIndex[s.Film.ID] = index
			p.Films = append(p.Films, s.Film)
		}
		p.Films[index].Shows = append(p.Films[index].Shows, s)
	}
	a.render(w, http.StatusOK, p)
}

func (a *app) seats(w http.ResponseWriter, r *http.Request) {
	a.renderSeats(w, r, a.current(r), http.StatusOK, "", nil)
}

func (a *app) renderSeats(w http.ResponseWriter, r *http.Request, u staffUser, status int, message string, selected []int) {
	id := number(r.PathValue("id"))
	show, err := scanShow(a.db.QueryRowContext(r.Context(), showQuery+` WHERE s.id = ?`, id))
	if err != nil {
		fail(w, err)
		return
	}
	taken, err := a.reserved(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	started := !show.Start.After(time.Now())
	p := page{Title: show.Film.Title, Section: "seats", User: u, Show: show, Started: started,
		Selling: u.Role == "cashier" && !started, Error: message,
		Free: show.Hall.Rows*show.Hall.Columns - len(taken)}
	checked := make(map[int]bool, len(selected))
	for _, seat := range selected {
		checked[seat] = true
	}
	for row := 1; row <= show.Hall.Rows; row++ {
		line := seatRow{Number: row}
		for column := 1; column <= show.Hall.Columns; column++ {
			id := (row-1)*show.Hall.Columns + column
			line.Seats = append(line.Seats, seatCell{ID: id, Number: column, Taken: taken[id], Selected: checked[id] && !started})
		}
		p.SeatRows = append(p.SeatRows, line)
	}
	a.render(w, status, p)
}

func (a *app) sellTicket(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireRole(w, r, "cashier")
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Не удалось прочитать выбранные места.", http.StatusBadRequest)
		return
	}
	seats := make([]int, 0, len(r.PostForm["seat"]))
	for _, value := range r.PostForm["seat"] {
		seats = append(seats, number(value))
	}
	slices.Sort(seats)
	id, err := a.sell(r.Context(), number(r.PathValue("id")), seats, u.Name)
	if err != nil {
		var message formError
		if errors.As(err, &message) {
			a.renderSeats(w, r, u, http.StatusConflict, message.Error(), seats)
			return
		}
		fail(w, err)
		return
	}
	target := fmt.Sprintf("/tickets/%d", id)
	if len(seats) > 1 {
		target += "/batch"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *app) receipt(w http.ResponseWriter, r *http.Request, batch bool) {
	u, ok := a.requireRole(w, r, "cashier")
	if !ok {
		return
	}
	p := page{Title: "Билет", Section: "ticket", User: u}
	id := number(r.PathValue("id"))
	var first ticket
	var screeningID int
	err := a.db.QueryRowContext(r.Context(), `SELECT id, screening_id, seat, price FROM tickets WHERE id = ? AND cashier = ?`,
		id, u.Name).Scan(&first.ID, &screeningID, &first.Seat, &first.Price)
	if err != nil {
		fail(w, err)
		return
	}
	p.Tickets = []ticket{first}
	if batch {
		members, err := a.batchMembers(r.Context(), id, screeningID, u.Name)
		if err != nil {
			fail(w, err)
			return
		}
		p.Tickets = append(p.Tickets, members...)
	}
	p.Show, err = scanShow(a.db.QueryRowContext(r.Context(), showQuery+` WHERE s.id = ?`, screeningID))
	if err != nil {
		fail(w, err)
		return
	}
	columns := p.Show.Hall.Columns
	for i := range p.Tickets {
		t := &p.Tickets[i]
		t.Row, t.Column = (t.Seat-1)/columns+1, (t.Seat-1)%columns+1
	}
	if len(p.Tickets) > 1 {
		p.Title = "Билеты"
	}
	a.render(w, http.StatusOK, p)
}

func (a *app) loginForm(w http.ResponseWriter, r *http.Request) {
	if u := a.current(r); u.Role != "" {
		redirectStaff(w, r, u)
		return
	}
	a.render(w, http.StatusOK, page{Title: "Вход", Section: "login"})
}

func redirectStaff(w http.ResponseWriter, r *http.Request, u staffUser) {
	target := "/#schedule"
	if u.Role == "admin" {
		target = "/staff"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	u, err := a.authenticate(r.Context(), strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("password"))
	if err != nil {
		var message formError
		if errors.As(err, &message) {
			a.render(w, http.StatusUnauthorized, page{Title: "Вход", Section: "login", Error: message.Error()})
			return
		}
		fail(w, err)
		return
	}
	now := time.Now()
	const duration = 8 * time.Hour
	if _, err := a.db.ExecContext(r.Context(), `DELETE FROM login_sessions WHERE expires <= ?`, now.Unix()); err != nil {
		fail(w, err)
		return
	}
	if err := a.removeSession(r); err != nil {
		fail(w, err)
		return
	}
	token := newSessionToken()
	_, err = a.db.ExecContext(r.Context(), `INSERT INTO login_sessions VALUES (?, ?, ?)`, sessionDigest(token), u.Name, now.Add(duration).Unix())
	if err != nil {
		fail(w, err)
		return
	}
	setSessionCookie(w, r, token, int(duration.Seconds()))
	redirectStaff(w, r, u)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: "kadr_session", Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
}

func (a *app) removeSession(r *http.Request) error {
	cookie, err := r.Cookie("kadr_session")
	if err != nil {
		return nil
	}
	_, err = a.db.ExecContext(r.Context(), `DELETE FROM login_sessions WHERE token_hash = ?`, sessionDigest(cookie.Value))
	return err
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if err := a.removeSession(r); err != nil {
		fail(w, err)
		return
	}
	setSessionCookie(w, r, "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
