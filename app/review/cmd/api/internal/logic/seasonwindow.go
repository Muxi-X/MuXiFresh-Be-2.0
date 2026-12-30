package logic

import (
	"MuXiFresh-Be-2.0/app/form/model"
	"time"
)

// Retain the shared date-window helper; explicit cycle filtering is passed
// separately to the query from model.ReviewWindow.
func seasonWindow(year int, season string) (time.Time, time.Time) {
	start, end, _ := model.ReviewWindow(year, season)
	return start, end
}
