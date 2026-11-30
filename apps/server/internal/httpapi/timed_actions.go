package httpapi

import (
	"errors"
	"net/http"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type setTimedActionBindingRequest struct {
	AssetID         string `json:"assetId"`
	Axis            string `json:"axis"`
	PreviousAxis    string `json:"previousAxis"`
	Variant         string `json:"variant"`
	Label           string `json:"label"`
	IsDefault       *bool  `json:"isDefault"`
	BindingOffsetMS int64  `json:"bindingOffsetMs"`
	Enabled         bool   `json:"enabled"`
}

func (handler *Handler) listTimedActionCandidates(response http.ResponseWriter, request *http.Request) {
	candidates, err := handler.timedActions.ListTimedActionCandidates(request.Context(), request.PathValue("libraryId"))
	if err != nil {
		writeTimedActionError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": candidates})
}

func (handler *Handler) listTimedActions(response http.ResponseWriter, request *http.Request) {
	tracks, err := handler.timedActions.ListRenditionTimedActions(request.Context(),
		request.PathValue("libraryId"), request.PathValue("renditionId"))
	if err != nil {
		writeTimedActionError(response, request, err)
		return
	}
	items := make([]renditionTimedActionResponse, 0, len(tracks))
	for _, track := range tracks {
		items = append(items, toRenditionTimedActionResponse(track))
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

func (handler *Handler) setTimedActionBinding(response http.ResponseWriter, request *http.Request) {
	var input setTimedActionBindingRequest
	if err := decodeJSONBody(response, request, &input); err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The timed-action binding is not valid.")
		return
	}
	track, err := handler.timedActions.SetTimedActionBinding(request.Context(), request.PathValue("libraryId"),
		request.PathValue("renditionId"), storage.SetTimedActionBindingParams{AssetID: input.AssetID, Axis: input.Axis,
			PreviousAxis: input.PreviousAxis, Variant: input.Variant, Label: input.Label, Default: input.IsDefault,
			BindingOffsetMS: input.BindingOffsetMS, Enabled: input.Enabled})
	if err != nil {
		writeTimedActionError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toRenditionTimedActionResponse(track))
}

func (handler *Handler) deleteTimedActionBinding(response http.ResponseWriter, request *http.Request) {
	// An omitted variant deletes the axis. An empty variant names its unnamed script.
	var variant *string
	if values, ok := request.URL.Query()["variant"]; ok {
		if len(values) != 1 {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The timed-action request is not valid.")
			return
		}
		variant = &values[0]
	}
	if err := handler.timedActions.DeleteTimedActionBinding(request.Context(), request.PathValue("libraryId"),
		request.PathValue("renditionId"), request.PathValue("axis"), variant); err != nil {
		writeTimedActionError(response, request, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func toRenditionTimedActionResponse(track storage.TimedActionTrack) renditionTimedActionResponse {
	return renditionTimedActionResponse{AssetID: track.AssetID, Axis: track.Axis, Variant: track.Variant,
		Label: track.Label, IsDefault: track.IsDefault, Status: track.ParseStatus,
		DiagnosticCode: track.DiagnosticCode, ParserVersion: track.ParserVersion,
		DetectedVersion: track.DetectedVersion, ActionCount: track.ActionCount,
		BindingOffsetMS: track.BindingOffsetMS, Enabled: track.Enabled, Confidence: track.Confidence,
		Summary: toTimedActionSummaryResponse(track)}
}

func toTimedActionSummaryResponse(track storage.TimedActionTrack) timedActionSummaryResponse {
	heatmap := track.Heatmap
	if heatmap == nil {
		heatmap = []int{}
	}
	return timedActionSummaryResponse{Version: track.SummaryVersion, Heatmap: heatmap,
		AverageSpeed: track.AverageSpeed, PeakSpeed: track.PeakSpeed, ActiveDurationMS: track.ActiveDurationMS}
}

func writeTimedActionError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrTimedActionInvalid):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The timed-action request is not valid.")
	case errors.Is(err, storage.ErrTimedActionNotFound):
		writeAPIError(response, request, http.StatusNotFound, "timed_action_not_found", "The timed-action binding was not found.")
	default:
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "The timed-action request could not be completed.")
	}
}
