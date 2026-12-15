package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

const (
	maxFeedbackMultipartBytes = 55 << 20 // 55 MB total across up to 5 images and form fields
	maxFeedbackJSONBytes      = 1 << 20
)

// SendFeedback satisfies the generated StrictServerInterface but is NOT mounted:
// handleSendFeedback wins in router.go so POST /feedback accepts both JSON and multipart.
func (s *Server) SendFeedback(_ context.Context, _ SendFeedbackRequestObject) (SendFeedbackResponseObject, error) {
	return SendFeedback401Response{}, nil
}

// handleSendFeedback is the feedback button (#25, #434): any signed-in person, at the root
// or in a town. The municipality comes from the resolved path only (tenancy.FromContext),
// never from the body. The route sits behind auth.RequireAuth; the handler checks the
// identity again.
func (s *Server) handleSendFeedback(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok || s.tracker == nil {
		writeAPIError(w, http.StatusUnauthorized, "Sign in to send feedback.")
		return
	}
	f, ok := readFeedbackRequest(w, r)
	if !ok {
		return
	}
	if t, ok := tenancy.FromContext(r.Context()); ok {
		f.TenantID = &t.ID
	}
	_, err := s.tracker.SendFeedback(r.Context(), tracker.Sender{
		IdentityID: id.RealIdentityID(), Email: id.RealEmail(), DisplayName: id.RealDisplayName(),
	}, f)
	if e, ok := trackerRefusal(err); ok {
		var ref *tracker.Refusal
		if errors.As(err, &ref) && ref.Status == http.StatusTooManyRequests {
			writeJSON(w, http.StatusTooManyRequests, e)
			return
		}
		writeJSON(w, http.StatusBadRequest, e)
		return
	}
	if err != nil {
		handlerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func readFeedbackRequest(w http.ResponseWriter, r *http.Request) (tracker.Feedback, bool) {
	mediaType := ""
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "We couldn't read that request.")
			return tracker.Feedback{}, false
		}
		mediaType = mt
	}
	switch mediaType {
	case "multipart/form-data":
		return readFeedbackMultipart(w, r)
	case "", "application/json":
		return readFeedbackJSON(w, r)
	default:
		writeAPIError(w, http.StatusBadRequest, "Send feedback as JSON or a multipart form.")
		return tracker.Feedback{}, false
	}
}

func readFeedbackJSON(w http.ResponseWriter, r *http.Request) (tracker.Feedback, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFeedbackJSONBytes)
	var body FeedbackInput
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		if tooLarge(err) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "The feedback request is too large.")
			return tracker.Feedback{}, false
		}
		writeAPIError(w, http.StatusBadRequest, "We couldn't read that request: "+err.Error())
		return tracker.Feedback{}, false
	}
	f := tracker.Feedback{
		Kind: string(body.Kind), Message: body.Message, PageURL: body.PageUrl,
		ScreenWidth: body.ScreenWidth, ScreenHeight: body.ScreenHeight,
	}
	if body.Browser != nil {
		f.Browser = *body.Browser
	}
	return f, true
}

func readFeedbackMultipart(w http.ResponseWriter, r *http.Request) (tracker.Feedback, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFeedbackMultipartBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil { // #nosec G120 -- the body is capped by MaxBytesReader above
		if tooLarge(err) {
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "The feedback images are larger than 55 MB together.", "images")
			return tracker.Feedback{}, false
		}
		writeAPIError(w, http.StatusBadRequest, "The form could not be read. Try again.")
		return tracker.Feedback{}, false
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	sw, ok := parseOptionalFeedbackInt(w, r.FormValue("screenWidth"), "screenWidth")
	if !ok {
		return tracker.Feedback{}, false
	}
	sh, ok := parseOptionalFeedbackInt(w, r.FormValue("screenHeight"), "screenHeight")
	if !ok {
		return tracker.Feedback{}, false
	}
	f := tracker.Feedback{
		Kind:         r.FormValue("kind"),
		Message:      r.FormValue("message"),
		PageURL:      r.FormValue("pageUrl"),
		Browser:      r.FormValue("browser"),
		ScreenWidth:  sw,
		ScreenHeight: sh,
	}

	headers := r.MultipartForm.File["images"]
	if len(headers) > tracker.MaxFeedbackImages {
		writeAPIErrorField(w, http.StatusBadRequest, fmt.Sprintf("Attach at most %d images.", tracker.MaxFeedbackImages), "images")
		return tracker.Feedback{}, false
	}
	for _, hdr := range headers {
		part, err := hdr.Open()
		if err != nil {
			writeAPIErrorField(w, http.StatusBadRequest, "The image could not be read. Try again.", "images")
			return tracker.Feedback{}, false
		}
		data, err := io.ReadAll(io.LimitReader(part, tracker.MaxFeedbackImageBytes+1))
		_ = part.Close()
		if err != nil {
			writeAPIErrorField(w, http.StatusBadRequest, "The image could not be read. Try again.", "images")
			return tracker.Feedback{}, false
		}
		f.Images = append(f.Images, tracker.FeedbackImage{Filename: hdr.Filename, File: data})
	}
	return f, true
}

func parseOptionalFeedbackInt(w http.ResponseWriter, raw, field string) (*int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, true
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Send the size of the window in pixels.", field)
		return nil, false
	}
	return &n, true
}
