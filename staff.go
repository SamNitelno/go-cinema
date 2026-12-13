package main

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func (a *app) staff(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireRole(w, r, "admin")
	if !ok {
		return
	}
	var show screening
	if id := number(r.URL.Query().Get("edit")); id > 0 {
		var err error
		show, err = scanShow(a.db.QueryRowContext(r.Context(), showQuery+` WHERE s.id = ?`, id))
		if err != nil {
			fail(w, err)
			return
		}
		if show.Sold > 0 || !show.Start.After(time.Now()) {
			a.renderStaff(w, r, u, http.StatusConflict, screening{}, "Редактировать можно будущий сеанс без проданных билетов.")
			return
		}
	}
	a.renderStaff(w, r, u, http.StatusOK, show, "")
}

func (a *app) renderStaff(w http.ResponseWriter, r *http.Request, u staffUser, status int, show screening, message string) {
	films, halls, err := a.catalogue(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	shows, err := a.upcoming(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	notices := map[string]string{
		"film": "Фильм добавлен.", "hall": "Зал добавлен.",
		"saved": "Сеанс сохранён.", "deleted": "Сеанс удалён.",
	}
	a.render(w, status, page{Title: "Управление", Section: "staff", User: u, Films: films, Halls: halls,
		Shows: shows, Show: show, Error: message, Notice: notices[r.URL.Query().Get("done")]})
}

func (a *app) finishStaff(w http.ResponseWriter, r *http.Request, u staffUser, err error, action string, show screening) {
	if err == nil {
		http.Redirect(w, r, "/staff?done="+action, http.StatusSeeOther)
		return
	}
	var message formError
	if errors.As(err, &message) {
		a.renderStaff(w, r, u, http.StatusBadRequest, show, message.Error())
		return
	}
	fail(w, err)
}

func validText(s string, maxLength int) bool {
	return s != "" && utf8.RuneCountInString(s) <= maxLength
}

func (a *app) addFilm(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireRole(w, r, "admin")
	if !ok {
		return
	}
	title := strings.TrimSpace(r.PostFormValue("title"))
	genre := strings.TrimSpace(r.PostFormValue("genre"))
	description := strings.TrimSpace(r.PostFormValue("description"))
	duration := number(r.PostFormValue("duration"))
	age := r.PostFormValue("age")
	validAge := age == "0" || age == "6" || age == "12" || age == "16" || age == "18"
	if !validText(title, 140) || !validText(genre, 80) || !validText(description, 2000) || duration < 1 || duration > 600 || !validAge {
		a.finishStaff(w, r, u, formError("Проверьте название, жанр, описание, длительность и возраст фильма."), "", screening{})
		return
	}
	result, err := a.db.ExecContext(r.Context(), `INSERT INTO films (title, genre, description, duration, age)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (title) DO NOTHING`, title, genre, description, duration, number(age))
	if err == nil {
		err = requireOne(result, "Фильм с таким названием уже есть.")
	}
	a.finishStaff(w, r, u, err, "film", screening{})
}

func (a *app) addHall(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireRole(w, r, "admin")
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	rows, columns := number(r.PostFormValue("rows")), number(r.PostFormValue("columns"))
	if !validText(name, 80) || rows < 1 || rows > 30 || columns < 1 || columns > 30 {
		a.finishStaff(w, r, u, formError("Укажите название зала, число рядов и мест в ряду от 1 до 30."), "", screening{})
		return
	}
	result, err := a.db.ExecContext(r.Context(), `INSERT INTO halls (name, rows, columns)
		VALUES (?, ?, ?) ON CONFLICT (name) DO NOTHING`, name, rows, columns)
	if err == nil {
		err = requireOne(result, "Зал с таким названием уже есть.")
	}
	a.finishStaff(w, r, u, err, "hall", screening{})
}

func (a *app) schedule(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireRole(w, r, "admin")
	if !ok {
		return
	}
	s := screening{ID: number(r.PostFormValue("id")), Price: number(r.PostFormValue("price"))}
	s.Film.ID, s.Hall.ID = number(r.PostFormValue("film")), number(r.PostFormValue("hall"))
	start, err := time.ParseInLocation("2006-01-02T15:04", r.PostFormValue("start"), cinemaZone)
	s.Start = start
	if err != nil || s.Price < 1 || s.Price > 100000 {
		a.finishStaff(w, r, u, formError("Укажите дату, время и цену от 1 до 100 000 ₽."), "", s)
		return
	}
	a.finishStaff(w, r, u, a.saveShow(r.Context(), s), "saved", s)
}

func (a *app) deleteShow(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireRole(w, r, "admin")
	if !ok {
		return
	}
	id := number(r.PathValue("id"))
	result, err := a.db.ExecContext(r.Context(), `DELETE FROM screenings WHERE id = ? AND starts > ?
		AND NOT EXISTS (SELECT 1 FROM tickets WHERE screening_id = ?)`, id, time.Now().Unix(), id)
	if err == nil {
		err = requireOne(result, "Удалить можно будущий сеанс без проданных билетов.")
	}
	a.finishStaff(w, r, u, err, "deleted", screening{})
}
