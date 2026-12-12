package dto

import (
	"time"
)

type SessionEntity struct {
}

type CreateSessionOutput struct {
	ID        string    `json:"id"`
	CourseId  string    `json:"course"`
	GroupId   string    `json:"group"`
	Title     string    `json:"title"`
	StartTime time.Time `json:"start"`
	EndTime   time.Time `json:"end"`
}

type CreateSessionInput struct {
	CourseId  string    `binding:"required"`
	GroupId   string    `binding:"required"`
	Title     string    `binding:"required"`
	StartTime time.Time `binding:"required"`
	EndTime   time.Time `binding:"required"`
}

// EditSessionInput is a sparse PATCH: a nil field was not sent and is left
// alone. Moving a session to another course or group is not a PATCH. Fields
// are named after the model so DefaultDtoToMap pairs them with their column;
// the request keys stay startTime and endTime.
type EditSessionInput struct {
	Title     *string    `json:"title"`
	Beginning *time.Time `json:"startTime" mapstructure:"startTime"`
	End       *time.Time `json:"endTime" mapstructure:"endTime"`
}
