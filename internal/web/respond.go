package web

import (
	"errors"
	"log"
	"net/http"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// redirect follows the house style: htmx requests get HX-Redirect, plain
// form posts a 303.
func redirect(w http.ResponseWriter, r *http.Request, to string) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("factory-hub: %v", err)
	http.Error(w, "Something went wrong.", http.StatusInternalServerError)
}

// actionError answers a refused UI action: a validation or conflict error
// becomes a 422 or 409 with its reason, anything else a 500.
func actionError(w http.ResponseWriter, r *http.Request, err error) {
	var verr *store.ValidationError
	switch {
	case errors.As(err, &verr):
		http.Error(w, verr.Error(), http.StatusUnprocessableEntity)
	case errors.Is(err, store.ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	default:
		serverError(w, err)
	}
}
