package garmin

import "context"

// WeightEntry is the numerical allowlist of Garmin's DateWeightDTO. Weight is
// kilograms; other measurements retain Garmin's values without conversion.
// Epoch dates, timestamps, identifiers and unknown fields are excluded.
type WeightEntry struct {
	CalendarDate   string   `json:"calendarDate,omitempty"`
	Weight         *float64 `json:"weight,omitempty"`
	BMI            *float64 `json:"bmi,omitempty"`
	BodyFat        *float64 `json:"bodyFat,omitempty"`
	BodyWater      *float64 `json:"bodyWater,omitempty"`
	BoneMass       *int64   `json:"boneMass,omitempty"`
	MuscleMass     *int64   `json:"muscleMass,omitempty"`
	PhysiqueRating *int64   `json:"physiqueRating,omitempty"`
	VisceralFat    *int64   `json:"visceralFat,omitempty"`
	MetabolicAge   *float64 `json:"metabolicAge,omitempty"`
	WeightDelta    *float64 `json:"weightDelta,omitempty"`
}

// WeightEntries preserves all returned entries, including multiple entries on
// the same day, within at most 364 inclusive local calendar dates.
func (c *Client) WeightEntries(ctx context.Context, startDate, endDate string) ([]WeightEntry, error) {
	if err := validateRange(startDate, endDate, 364); err != nil {
		return nil, err
	}
	return readHealth[[]WeightEntry](ctx, c, cacheRequest{"weight-entries", startDate, endDate},
		"/weight-service/weight/all/"+startDate+"/"+endDate, nil)
}
