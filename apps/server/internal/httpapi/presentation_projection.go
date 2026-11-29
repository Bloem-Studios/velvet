package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// presentationProjectionStore is the optional storage capability behind an
// administrator's projection correction.
type presentationProjectionStore interface {
	GetPresentationProjection(context.Context, string, string) (storage.PresentationProjectionState, error)
	SetPresentationProjection(context.Context, string, string, storage.PresentationProjectionOverride,
		storage.ProjectionEvidenceExpectation) (storage.PresentationProjectionState, error)
	ResetPresentationProjection(context.Context, string, string,
		storage.ProjectionEvidenceExpectation) (storage.PresentationProjectionState, error)
}

type setPresentationProjectionRequest struct {
	Kind             string `json:"kind"`
	Projection       string `json:"projection"`
	StereoLayout     string `json:"stereoLayout"`
	EyeOrder         string `json:"eyeOrder"`
	LensProfile      string `json:"lensProfile"`
	ExpectedRevision string `json:"expectedRevision"`
}

type resetPresentationProjectionRequest struct {
	ExpectedRevision string `json:"expectedRevision"`
}

type projectionEvidenceStateResponse struct {
	Origin       string  `json:"origin"`
	Value        string  `json:"value"`
	Confidence   float64 `json:"confidence"`
	ReviewStatus string  `json:"reviewStatus"`
}

type presentationProjectionResponse struct {
	PresentationID string                           `json:"presentationId"`
	Kind           string                           `json:"kind"`
	Projection     string                           `json:"projection"`
	StereoLayout   string                           `json:"stereoLayout"`
	EyeOrder       string                           `json:"eyeOrder"`
	LensProfile    string                           `json:"lensProfile"`
	HorizontalFOV  float64                          `json:"horizontalFov"`
	VerticalFOV    float64                          `json:"verticalFov"`
	Evidence       *projectionEvidenceStateResponse `json:"evidence"`
	Revision       string                           `json:"revision"`
}

func toPresentationProjectionResponse(state storage.PresentationProjectionState) presentationProjectionResponse {
	response := presentationProjectionResponse{PresentationID: state.PresentationID, Kind: state.Kind,
		Projection: state.Projection, StereoLayout: state.StereoLayout, EyeOrder: state.EyeOrder,
		LensProfile: state.LensProfile, HorizontalFOV: state.HorizontalFOV, VerticalFOV: state.VerticalFOV,
		Revision: state.Revision}
	if state.Evidence != nil {
		response.Evidence = &projectionEvidenceStateResponse{Origin: state.Evidence.Origin, Value: state.Evidence.Value,
			Confidence: state.Evidence.Confidence, ReviewStatus: state.Evidence.ReviewStatus}
	}
	return response
}

func (handler *Handler) presentationProjections(response http.ResponseWriter, request *http.Request) (presentationProjectionStore, bool) {
	store, ok := handler.libraries.(presentationProjectionStore)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"Presentation projections are unavailable.")
		return nil, false
	}
	return store, true
}

func (handler *Handler) getPresentationProjection(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.presentationProjections(response, request)
	if !ok {
		return
	}
	state, err := store.GetPresentationProjection(request.Context(), request.PathValue("libraryId"),
		request.PathValue("presentationId"))
	if err != nil {
		writePresentationProjectionError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toPresentationProjectionResponse(state))
}

func (handler *Handler) setPresentationProjection(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.presentationProjections(response, request)
	if !ok {
		return
	}
	var input setPresentationProjectionRequest
	if err := decodeJSONBody(response, request, &input); err != nil || input.ExpectedRevision == "" {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The request body is not valid.")
		return
	}
	state, err := store.SetPresentationProjection(request.Context(), request.PathValue("libraryId"),
		request.PathValue("presentationId"), storage.PresentationProjectionOverride{Kind: input.Kind,
			Projection: input.Projection, StereoLayout: input.StereoLayout, EyeOrder: input.EyeOrder,
			LensProfile: input.LensProfile}, storage.ProjectionEvidenceExpectation{Revision: input.ExpectedRevision})
	if err != nil {
		writePresentationProjectionError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toPresentationProjectionResponse(state))
}

func (handler *Handler) resetPresentationProjection(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.presentationProjections(response, request)
	if !ok {
		return
	}
	var input resetPresentationProjectionRequest
	if err := decodeJSONBody(response, request, &input); err != nil || input.ExpectedRevision == "" {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The request body is not valid.")
		return
	}
	state, err := store.ResetPresentationProjection(request.Context(), request.PathValue("libraryId"),
		request.PathValue("presentationId"), storage.ProjectionEvidenceExpectation{Revision: input.ExpectedRevision})
	if err != nil {
		writePresentationProjectionError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toPresentationProjectionResponse(state))
}

func writePresentationProjectionError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrPresentationProjectionNotFound):
		writeAPIError(response, request, http.StatusNotFound, "presentation_not_found", "The presentation was not found.")
	case errors.Is(err, storage.ErrPresentationProjectionInvalid):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_presentation_projection",
			"The presentation projection is not valid.")
	case errors.Is(err, storage.ErrProjectionEvidenceChanged):
		writeAPIError(response, request, http.StatusConflict, "projection_evidence_changed",
			"The projection changed since it was read. Read it again before retrying.")
	case errors.Is(err, storage.ErrPresentationNotScannerManaged):
		writeAPIError(response, request, http.StatusConflict, "presentation_not_scanner_managed",
			"Only a presentation the scanner manages can be reset to detection.")
	case errors.Is(err, storage.ErrVRLayoutBusy):
		writeAPIError(response, request, http.StatusServiceUnavailable, "vr_layout_busy",
			"VR layouts are being changed. Retry shortly.")
	case errors.Is(err, storage.ErrPresentationOffline):
		writeAPIError(response, request, http.StatusConflict, "presentation_offline",
			"None of the presentation's files is available to detect from.")
	default:
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
			"The presentation projection could not be changed.")
	}
}
