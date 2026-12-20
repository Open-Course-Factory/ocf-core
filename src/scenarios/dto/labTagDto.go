package dto

import "github.com/google/uuid"

type CreateLabTagInput struct {
	Key      string `json:"key" mapstructure:"key"`
	NameFr   string `json:"name_fr" mapstructure:"name_fr"`
	NameEn   string `json:"name_en" mapstructure:"name_en"`
	Color    string `json:"color" mapstructure:"color"`
	Position int    `json:"position" mapstructure:"position"`
}

// EditLabTagInput changes a tag. Key is here only so that sending it is
// refused rather than ignored: it never changes.
type EditLabTagInput struct {
	Key      *string `json:"key" mapstructure:"key"`
	NameFr   *string `json:"name_fr" mapstructure:"name_fr"`
	NameEn   *string `json:"name_en" mapstructure:"name_en"`
	Color    *string `json:"color" mapstructure:"color"`
	Position *int    `json:"position" mapstructure:"position"`
}

type LabTagOutput struct {
	ID       uuid.UUID `json:"id"`
	Key      string    `json:"key"`
	NameFr   string    `json:"name_fr"`
	NameEn   string    `json:"name_en"`
	Color    string    `json:"color"`
	Position int       `json:"position"`
}
