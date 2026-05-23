package app

import (
	"time"

	"gorm.io/gorm"
)

type Model struct {
	ID        string `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`
}

type DownloadableModel struct {
	Model
	Downloadable
}

type Thumbnail struct {
	DownloadableModel
}
