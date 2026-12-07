package services

import (
	"encoding/json"
	"fmt"
	"log"
	"time"

	"soli/formations/src/audit/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// AuditService provides methods for creating audit log entries
type AuditService interface {
	LogAuthentication(ctx *gin.Context, eventType models.AuditEventType, userID *uuid.UUID, email string, status string, errorMsg string)
	LogBilling(ctx *gin.Context, eventType models.AuditEventType, userID *uuid.UUID, targetID *uuid.UUID, targetType string, amount *float64, currency string, metadata map[string]any)
	LogSecurityEvent(ctx *gin.Context, eventType models.AuditEventType, userID *uuid.UUID, targetID *uuid.UUID, action string, severity models.AuditSeverity)
	Log(entry models.AuditLogCreate) error
}

type auditService struct {
	db *gorm.DB
}

// NewAuditService creates a new audit logging service
func NewAuditService(db *gorm.DB) AuditService {
	return &auditService{db: db}
}

// Log creates a new audit log entry with the provided details
func (as *auditService) Log(entry models.AuditLogCreate) error {
	auditLog := newAuditLog(entry)

	result := as.db.Create(auditLog)
	if result.Error != nil {
		log.Printf("❌ [AUDIT] Failed to create audit log: %v", result.Error)
		return result.Error
	}

	// Log to console for immediate visibility (can be disabled in production)
	logLevel := "INFO"
	switch entry.Severity {
	case models.AuditSeverityWarning:
		logLevel = "WARN"
	case models.AuditSeverityError, models.AuditSeverityCritical:
		logLevel = "ERROR"
	}

	log.Printf("[AUDIT:%s] %s | Actor: %s | Target: %s (%s) | Status: %s",
		logLevel,
		entry.EventType,
		entry.ActorEmail,
		entry.TargetName,
		entry.TargetType,
		entry.Status,
	)

	return nil
}

// newAuditLog builds the row Log writes for entry.
func newAuditLog(entry models.AuditLogCreate) *models.AuditLog {
	// Ensure Metadata is valid JSON (empty string is invalid for jsonb)
	metadata := entry.Metadata
	if metadata == "" {
		metadata = "{}" // Use empty JSON object instead of empty string
	}

	return &models.AuditLog{
		EventType:      entry.EventType,
		Severity:       entry.Severity,
		ActorID:        entry.ActorID,
		ActorEmail:     entry.ActorEmail,
		ActorIP:        entry.ActorIP,
		ActorUserAgent: entry.ActorUserAgent,
		TargetID:       entry.TargetID,
		TargetType:     entry.TargetType,
		TargetName:     entry.TargetName,
		OrganizationID: entry.OrganizationID,
		GroupID:        entry.GroupID,
		OnBehalfOfID:   entry.OnBehalfOfID,
		Action:         entry.Action,
		Status:         entry.Status,
		ErrorMessage:   entry.ErrorMessage,
		Metadata:       metadata,
		Amount:         entry.Amount,
		Currency:       entry.Currency,
		RequestID:      entry.RequestID,
		SessionID:      entry.SessionID,
		CreatedAt:      time.Now(),
		ExpiresAt:      time.Now().AddDate(retentionYears(entry), 0, 0),
	}
}

// retentionYears is the entry's own retention, or the default of one year.
func retentionYears(entry models.AuditLogCreate) int {
	if entry.RetentionYears > 0 {
		return entry.RetentionYears
	}
	return 1
}

// LogAll writes entries with tx in one statement: all of them or none. An
// action audited before it runs passes its own transaction, so that what it
// records alongside (a block, say) commits with the trail or not at all.
func LogAll(tx *gorm.DB, entries []models.AuditLogCreate) error {
	if len(entries) == 0 {
		return nil
	}
	rows := make([]*models.AuditLog, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, newAuditLog(entry))
	}
	if err := tx.Create(&rows).Error; err != nil {
		log.Printf("❌ [AUDIT] Failed to create %d audit logs: %v", len(rows), err)
		return err
	}
	return nil
}

// LogAuthentication logs authentication-related events
func (as *auditService) LogAuthentication(ctx *gin.Context, eventType models.AuditEventType, userID *uuid.UUID, email string, status string, errorMsg string) {
	severity := models.AuditSeverityInfo
	if status == "failed" {
		severity = models.AuditSeverityWarning
	}

	entry := models.AuditLogCreate{
		EventType:      eventType,
		Severity:       severity,
		ActorID:        userID,
		ActorEmail:     email,
		ActorIP:        getClientIP(ctx),
		ActorUserAgent: getUserAgent(ctx),
		Action:         fmt.Sprintf("User %s", eventType),
		Status:         status,
		ErrorMessage:   errorMsg,
		RequestID:      getRequestID(ctx),
		SessionID:      getSessionID(ctx),
	}
	applyImpersonationFromContext(ctx, &entry)
	as.Log(entry)
}

// LogBilling logs billing and payment-related events
func (as *auditService) LogBilling(ctx *gin.Context, eventType models.AuditEventType, userID *uuid.UUID, targetID *uuid.UUID, targetType string, amount *float64, currency string, metadata map[string]any) {
	metadataJSON, _ := json.Marshal(metadata)

	severity := models.AuditSeverityInfo
	if eventType == models.AuditEventPaymentFailed {
		severity = models.AuditSeverityWarning
	}

	entry := models.AuditLogCreate{
		EventType:      eventType,
		Severity:       severity,
		ActorID:        userID,
		ActorEmail:     getActorEmail(ctx),
		ActorIP:        getClientIP(ctx),
		ActorUserAgent: getUserAgent(ctx),
		TargetID:       targetID,
		TargetType:     targetType,
		Action:         fmt.Sprintf("Billing event: %s", eventType),
		Status:         "success",
		Metadata:       string(metadataJSON),
		Amount:         amount,
		Currency:       currency,
		RequestID:      getRequestID(ctx),
		SessionID:      getSessionID(ctx),
	}
	applyImpersonationFromContext(ctx, &entry)
	as.Log(entry)
}

// LogSecurityEvent logs security-related events
func (as *auditService) LogSecurityEvent(ctx *gin.Context, eventType models.AuditEventType, userID *uuid.UUID, targetID *uuid.UUID, action string, severity models.AuditSeverity) {
	entry := models.AuditLogCreate{
		EventType:      eventType,
		Severity:       severity,
		ActorID:        userID,
		ActorEmail:     getActorEmail(ctx),
		ActorIP:        getClientIP(ctx),
		ActorUserAgent: getUserAgent(ctx),
		TargetID:       targetID,
		Action:         action,
		Status:         "detected",
		RequestID:      getRequestID(ctx),
		SessionID:      getSessionID(ctx),
	}
	applyImpersonationFromContext(ctx, &entry)
	as.Log(entry)
}

// Helper functions to extract context information

func getClientIP(ctx *gin.Context) string {
	if ctx == nil || ctx.Request == nil {
		return ""
	}
	// Try to get real IP from X-Forwarded-For or X-Real-IP headers
	ip := ctx.GetHeader("X-Forwarded-For")
	if ip == "" {
		ip = ctx.GetHeader("X-Real-IP")
	}
	if ip == "" {
		ip = ctx.ClientIP()
	}
	return ip
}

func getRequestID(ctx *gin.Context) string {
	if ctx == nil {
		return ""
	}
	// Try to get request ID from header (if set by reverse proxy/middleware)
	var requestID string
	if ctx.Request != nil {
		requestID = ctx.GetHeader("X-Request-ID")
	}
	if requestID == "" {
		// Generate a new one if not present
		requestID = uuid.New().String()
		ctx.Set("request_id", requestID)
	}
	return requestID
}

// getUserAgent returns the request User-Agent or "" if the request is unset
// (e.g. in tests that build a gin.Context without an HTTP request).
func getUserAgent(ctx *gin.Context) string {
	if ctx == nil || ctx.Request == nil {
		return ""
	}
	return ctx.Request.UserAgent()
}

func getSessionID(ctx *gin.Context) string {
	// Try to get session ID from context (set by auth middleware)
	if sessionID, exists := ctx.Get("session_id"); exists {
		return sessionID.(string)
	}
	return ""
}

func getActorEmail(ctx *gin.Context) string {
	// Try to get actor email from context (set by auth middleware)
	if email, exists := ctx.Get("user_email"); exists {
		return email.(string)
	}
	return ""
}

// applyImpersonationFromContext rewrites the entry's ActorID to the real
// human (impersonator) and records the impersonated user in OnBehalfOfID,
// when the request context indicates an active impersonation.
//
// Behaviour:
//   - No "impersonatorId" in ctx → entry left unchanged.
//   - Malformed impersonatorId   → entry left unchanged (no panic).
//   - entry.OnBehalfOfID already set → entry left unchanged (explicit caller wins).
//   - Otherwise: OnBehalfOfID = current ActorID (the impersonation middleware
//     has already substituted ctx.userId to the target), ActorID = impersonator.
func applyImpersonationFromContext(ctx *gin.Context, entry *models.AuditLogCreate) {
	if ctx == nil {
		return
	}
	raw, exists := ctx.Get("impersonatorId")
	if !exists {
		return
	}
	impersonatorStr, ok := raw.(string)
	if !ok {
		return
	}
	ApplyImpersonation(entry, impersonatorStr)
}

// ApplyImpersonation records an impersonated action on entry: the human
// administrator impersonatorID becomes the actor, and the entry's actor (the
// impersonated user) moves to OnBehalfOfID. Nothing changes when
// impersonatorID is empty or not a UUID, or when the caller already set
// OnBehalfOfID.
func ApplyImpersonation(entry *models.AuditLogCreate, impersonatorID string) {
	if entry == nil || impersonatorID == "" || entry.OnBehalfOfID != nil {
		return
	}
	impersonatorUUID, err := uuid.Parse(impersonatorID)
	if err != nil {
		// Malformed value — fail gracefully, do not corrupt the entry.
		return
	}
	entry.OnBehalfOfID = entry.ActorID
	entry.ActorID = &impersonatorUUID
}
