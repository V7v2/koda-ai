package domain

import "time"

// Task represents an execution task managed by Koda Command.
type Task struct {
	ID                 string    `json:"id"`
	OwnerID            string    `json:"ownerId,omitempty"`
	Objective          string    `json:"objective"`
	Role               string    `json:"role"`
	ModelID            string    `json:"modelId"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt,omitempty"`
	Status             string    `json:"status"`
	Log                []string  `json:"log,omitempty"`
	ArtifactPath       string    `json:"artifactPath,omitempty"`
	VerificationResult string    `json:"verificationResult,omitempty"`
	ErrorDetail        string    `json:"errorDetail,omitempty"`
}
