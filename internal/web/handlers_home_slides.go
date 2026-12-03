// Package web — Lane S2 (Elprof): admin CRUD for the home hero
// slides, plus the FAQ and store-contact settings forms on the
// settings page. All routes are admin-only (PermAccessSettings,
// same gate as the settings page itself).
package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"cashierpos-go/internal/rbac"
	"cashierpos-go/internal/store"
)

type slidesListData struct {
	Slides []store.HomeSlide
}

type slideFormData struct {
	Slide store.HomeSlide
	IsNew bool
}

func (s *Server) handleSlidesList(w http.ResponseWriter, r *http.Request) {
	_ = s.render(w, r, "slides_list.html", Page{Title: "شرائح الصفحة الرئيسية",
		Data: slidesListData{Slides: s.Store.ListHomeSlides()}})
}

func (s *Server) handleSlideForm(w http.ResponseWriter, r *http.Request) {
	data := slideFormData{IsNew: true, Slide: store.HomeSlide{IsActive: true, SortOrder: 1}}
	if idStr := r.PathValue("id"); idStr != "" {
		id, err := pathID(r, "id")
		if err != nil {
			s.renderAdminErr(w, r, "slides_form.html", Page{Title: "تعديل شريحة"}, err)
			return
		}
		sl, err := s.Store.GetHomeSlide(id)
		if err != nil {
			s.renderAdminErr(w, r, "slides_form.html", Page{Title: "تعديل شريحة"}, err)
			return
		}
		data.IsNew = false
		data.Slide = sl
	}
	_ = s.render(w, r, "slides_form.html", Page{Title: "شريحة", Data: data})
}

func slideInputFromForm(r *http.Request) store.HomeSlide {
	order, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("sort_order")))
	return store.HomeSlide{
		Title:     strings.TrimSpace(r.FormValue("title")),
		Subtitle:  strings.TrimSpace(r.FormValue("subtitle")),
		ImageURL:  strings.TrimSpace(r.FormValue("image_url")),
		LinkURL:   strings.TrimSpace(r.FormValue("link_url")),
		SortOrder: order,
		IsActive:  r.FormValue("is_active") == "1",
	}
}

func (s *Server) handleSlideCreate(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	sl := slideInputFromForm(r)
	if _, err := s.Store.CreateHomeSlide(r.Context(), u, sl); err != nil {
		s.renderAdminErr(w, r, "slides_form.html", Page{Title: "شريحة جديدة",
			Data: slideFormData{IsNew: true, Slide: sl}}, err)
		return
	}
	http.Redirect(w, r, "/settings/slides", http.StatusSeeOther)
}

func (s *Server) handleSlideUpdate(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	id, err := pathID(r, "id")
	if err != nil {
		s.renderAdminErr(w, r, "slides_form.html", Page{Title: "تعديل شريحة"}, err)
		return
	}
	sl := slideInputFromForm(r)
	if err := s.Store.UpdateHomeSlide(r.Context(), u, id, sl); err != nil {
		sl.ID = id
		s.renderAdminErr(w, r, "slides_form.html", Page{Title: "تعديل شريحة",
			Data: slideFormData{IsNew: false, Slide: sl}}, err)
		return
	}
	http.Redirect(w, r, "/settings/slides", http.StatusSeeOther)
}

func (s *Server) handleSlideDelete(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	id, err := pathID(r, "id")
	if err == nil {
		_ = s.Store.DeleteHomeSlide(r.Context(), u, id)
	}
	http.Redirect(w, r, "/settings/slides", http.StatusSeeOther)
}

// handleSettingsFAQ saves the store_faq JSON from the settings page.
// Invalid JSON, or a save with no valid entry at all, is refused by
// the store layer and nothing is saved; entries with an empty question
// or answer are dropped and the notice says how many were dropped.
// The settings page re-renders with the Arabic error on refusal.
func (s *Server) handleSettingsFAQ(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	dropped, err := s.Store.SaveFAQ(r.Context(), u, r.FormValue("faq_json"))
	notice := "تم حفظ الأسئلة الشائعة"
	if err == nil && dropped > 0 {
		notice = fmt.Sprintf("تم حفظ الأسئلة الشائعة — تم تجاهل %d سؤال غير مكتمل", dropped)
	}
	s.settingsReload(w, r, notice, err)
}

// handleSettingsContact saves the three store contact keys from the
// settings page (hotline / email / WhatsApp — all optional).
func (s *Server) handleSettingsContact(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	err := s.Store.SaveStoreContact(r.Context(), u, store.StoreContact{
		Hotline:  strings.TrimSpace(r.FormValue("store_hotline")),
		Email:    strings.TrimSpace(r.FormValue("store_email")),
		WhatsApp: strings.TrimSpace(r.FormValue("store_whatsapp")),
	})
	s.settingsReload(w, r, "تم حفظ بيانات التواصل", err)
}

// registerHomeSlideRoutes registers the Lane S2 admin routes. Called
// from registerAdminRoutes (handlers_admin.go); the gate is
// PermAccessSettings, the same as the settings page.
func (s *Server) registerHomeSlideRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /settings/slides", s.RequirePerm(rbac.PermAccessSettings, s.handleSlidesList))
	m.HandleFunc("GET /settings/slides/new", s.RequirePerm(rbac.PermAccessSettings, s.handleSlideForm))
	m.HandleFunc("POST /settings/slides/new", s.RequirePerm(rbac.PermAccessSettings, s.handleSlideCreate))
	m.HandleFunc("GET /settings/slides/{id}/edit", s.RequirePerm(rbac.PermAccessSettings, s.handleSlideForm))
	m.HandleFunc("POST /settings/slides/{id}/edit", s.RequirePerm(rbac.PermAccessSettings, s.handleSlideUpdate))
	m.HandleFunc("POST /settings/slides/{id}/delete", s.RequirePerm(rbac.PermAccessSettings, s.handleSlideDelete))
	m.HandleFunc("POST /settings/faq", s.RequirePerm(rbac.PermAccessSettings, s.handleSettingsFAQ))
	m.HandleFunc("POST /settings/contact", s.RequirePerm(rbac.PermAccessSettings, s.handleSettingsContact))
}
