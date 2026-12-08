package services

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"sort"
	"strings"
	"time"

	config "soli/formations/src/configuration"
	configServices "soli/formations/src/configuration/services"
	"soli/formations/src/utils"

	"gorm.io/gorm"
)

type EmailService interface {
	SendEmail(to, subject, body string) error
	SendEmailWithAttachment(to, subject, body, attachmentName, attachmentBase64 string) error
	SendPasswordResetEmail(to, resetToken, resetURL string) error
	SendTemplatedEmail(to, templateName string, variables map[string]any) error
	SendAlternativeEmail(to, subject, html, text string, headers map[string]string) error
}

type emailService struct {
	smtpHost        string
	smtpPort        string
	smtpUsername    string
	smtpPassword    string
	fromEmail       string
	fromName        string
	db              *gorm.DB
	templateService TemplateService
}

func NewEmailService() EmailService {
	return &emailService{
		smtpHost:     config.GetEnv("SMTP_HOST", "smtp.gmail.com"),
		smtpPort:     config.GetEnv("SMTP_PORT", "587"),
		smtpUsername: config.GetEnv("SMTP_USERNAME", ""),
		smtpPassword: config.GetEnv("SMTP_PASSWORD", ""),
		fromEmail:    config.GetEnv("SMTP_FROM_EMAIL", "noreply@yourdomain.com"),
		fromName:     config.GetEnv("SMTP_FROM_NAME", "Labinux"),
		db:           nil, // Will be set when used with templates
	}
}

func NewEmailServiceWithDB(db *gorm.DB) EmailService {
	return &emailService{
		smtpHost:        config.GetEnv("SMTP_HOST", "smtp.gmail.com"),
		smtpPort:        config.GetEnv("SMTP_PORT", "587"),
		smtpUsername:    config.GetEnv("SMTP_USERNAME", ""),
		smtpPassword:    config.GetEnv("SMTP_PASSWORD", ""),
		fromEmail:       config.GetEnv("SMTP_FROM_EMAIL", "noreply@yourdomain.com"),
		fromName:        config.GetEnv("SMTP_FROM_NAME", "Labinux"),
		db:              db,
		templateService: NewTemplateService(db),
	}
}

func (s *emailService) SendEmail(to, subject, body string) error {
	// Validate configuration
	if s.smtpUsername == "" || s.smtpPassword == "" {
		return fmt.Errorf("SMTP credentials not configured. Please set SMTP_USERNAME and SMTP_PASSWORD environment variables")
	}

	// Build email message
	from := fmt.Sprintf("%s <%s>", s.fromName, s.fromEmail)

	msg := []byte(fmt.Sprintf(
		"From: %s\r\n"+
			"To: %s\r\n"+
			"Subject: %s\r\n"+
			"MIME-Version: 1.0\r\n"+
			"Content-Type: text/html; charset=UTF-8\r\n"+
			"\r\n"+
			"%s\r\n",
		from, to, subject, body,
	))

	addr := fmt.Sprintf("%s:%s", s.smtpHost, s.smtpPort)

	// Port 465 requires implicit TLS, port 587 uses STARTTLS
	if s.smtpPort == "465" {
		return s.sendMailTLS(addr, from, to, msg)
	} else {
		return s.sendMailSTARTTLS(addr, from, to, msg)
	}
}

// SendEmailWithAttachment sends an HTML email with a single file attachment.
// The attachment content must be base64-encoded. This method builds a MIME multipart
// message to keep the attachment separate from the HTML body, avoiding SMTP line
// length limits when embedding large data (e.g., screenshots).
func (s *emailService) SendEmailWithAttachment(to, subject, body, attachmentName, attachmentBase64 string) error {
	if s.smtpUsername == "" || s.smtpPassword == "" {
		return fmt.Errorf("SMTP credentials not configured")
	}

	from := fmt.Sprintf("%s <%s>", s.fromName, s.fromEmail)
	boundary := "----=_OCF_Boundary_" + fmt.Sprintf("%d", time.Now().UnixNano())

	// Wrap base64 at 76 chars per line (RFC 2045)
	var wrappedAttachment strings.Builder
	for i := 0; i < len(attachmentBase64); i += 76 {
		end := min(i+76, len(attachmentBase64))
		wrappedAttachment.WriteString(attachmentBase64[i:end] + "\r\n")
	}

	msg := fmt.Sprintf(
		"From: %s\r\n"+
			"To: %s\r\n"+
			"Subject: %s\r\n"+
			"MIME-Version: 1.0\r\n"+
			"Content-Type: multipart/mixed; boundary=\"%s\"\r\n"+
			"\r\n"+
			"--%s\r\n"+
			"Content-Type: text/html; charset=UTF-8\r\n"+
			"\r\n"+
			"%s\r\n"+
			"\r\n"+
			"--%s\r\n"+
			"Content-Type: image/png\r\n"+
			"Content-Disposition: attachment; filename=\"%s\"\r\n"+
			"Content-Transfer-Encoding: base64\r\n"+
			"\r\n"+
			"%s"+
			"--%s--\r\n",
		from, to, subject, boundary,
		boundary, body,
		boundary, attachmentName, wrappedAttachment.String(), boundary,
	)

	addr := fmt.Sprintf("%s:%s", s.smtpHost, s.smtpPort)

	if s.smtpPort == "465" {
		return s.sendMailTLS(addr, from, to, []byte(msg))
	}
	return s.sendMailSTARTTLS(addr, from, to, []byte(msg))
}

// SendAlternativeEmail sends one message as HTML and plain text, the client
// showing the one it can, with extra headers such as List-Unsubscribe. The
// subject may hold any UTF-8: it is encoded for the header.
func (s *emailService) SendAlternativeEmail(to, subject, html, text string, headers map[string]string) error {
	if s.smtpUsername == "" || s.smtpPassword == "" {
		return fmt.Errorf("SMTP credentials not configured")
	}
	from := fmt.Sprintf("%s <%s>", s.fromName, s.fromEmail)
	addr := fmt.Sprintf("%s:%s", s.smtpHost, s.smtpPort)
	now := time.Now()
	msg := alternativeMessage(from, to, subject, html, text, headers, fmt.Sprintf("OCF_Alt_%d", now.UnixNano()), now)
	if s.smtpPort == "465" {
		return s.sendMailTLS(addr, from, to, msg)
	}
	return s.sendMailSTARTTLS(addr, from, to, msg)
}

// alternativeMessage is the multipart/alternative message SendAlternativeEmail
// sends: plain text first, as RFC 2046 orders them, the client's favourite last.
// Its Date and Message-ID (the boundary, unique per message, at the sender's
// domain) are written here: spam filters mark down a message without them.
func alternativeMessage(from, to, subject, html, text string, headers map[string]string, boundary string, sent time.Time) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nMIME-Version: 1.0\r\n",
		from, to, mime.QEncoding.Encode("utf-8", subject), sent.Format(time.RFC1123Z), boundary, senderDomain(from))
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(&b, "%s: %s\r\n", name, headers[name])
	}
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", boundary)
	for _, part := range []struct{ contentType, body string }{{"text/plain", text}, {"text/html", html}} {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n", boundary, part.contentType)
		encoded := base64.StdEncoding.EncodeToString([]byte(part.body))
		for i := 0; i < len(encoded); i += 76 {
			b.WriteString(encoded[i:min(i+76, len(encoded))] + "\r\n")
		}
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return []byte(b.String())
}

// senderDomain is the domain of from ("Name <user@domain>"), "localhost"
// when it has none.
func senderDomain(from string) string {
	_, domain, ok := strings.Cut(strings.TrimSuffix(from, ">"), "@")
	if !ok || domain == "" {
		return "localhost"
	}
	return domain
}

// sendMailSTARTTLS sends email using port 587 (STARTTLS)
func (s *emailService) sendMailSTARTTLS(addr, from, to string, msg []byte) error {
	auth := smtp.PlainAuth("", s.smtpUsername, s.smtpPassword, s.smtpHost)
	err := smtp.SendMail(addr, auth, s.fromEmail, []string{to}, msg)
	if err != nil {
		return fmt.Errorf("failed to send email via STARTTLS: %w", err)
	}
	return nil
}

// sendMailTLS sends email using port 465 (implicit TLS)
func (s *emailService) sendMailTLS(addr, from, to string, msg []byte) error {
	// TLS config
	tlsConfig := &tls.Config{
		ServerName: s.smtpHost,
		MinVersion: tls.VersionTLS12,
	}

	// Connect with timeout
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
	}

	// Establish TLS connection
	conn, err := tls.DialWithDialer(dialer, "tcp", addr, tlsConfig)
	if err != nil {
		return fmt.Errorf("failed to connect to SMTP server with TLS: %w", err)
	}
	defer conn.Close()

	// Create SMTP client
	client, err := smtp.NewClient(conn, s.smtpHost)
	if err != nil {
		return fmt.Errorf("failed to create SMTP client: %w", err)
	}
	defer client.Quit()

	// Authenticate
	auth := smtp.PlainAuth("", s.smtpUsername, s.smtpPassword, s.smtpHost)
	if err = client.Auth(auth); err != nil {
		return fmt.Errorf("SMTP authentication failed: %w", err)
	}

	// Set sender
	if err = client.Mail(s.fromEmail); err != nil {
		return fmt.Errorf("failed to set sender: %w", err)
	}

	// Set recipient
	if err = client.Rcpt(to); err != nil {
		return fmt.Errorf("failed to set recipient: %w", err)
	}

	// Send message
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("failed to get data writer: %w", err)
	}

	_, err = writer.Write(msg)
	if err != nil {
		return fmt.Errorf("failed to write message: %w", err)
	}

	err = writer.Close()
	if err != nil {
		return fmt.Errorf("failed to close writer: %w", err)
	}

	utils.Info("Email sent successfully via TLS (port 465) to: %s", to)
	return nil
}

func (s *emailService) SendPasswordResetEmail(to, resetToken, resetURL string) error {
	resetLink := fmt.Sprintf("%s?token=%s", resetURL, resetToken)
	variables := map[string]any{
		"ResetLink": resetLink,
		"ResetURL":  resetURL,
		"Token":     resetToken,
	}
	return s.SendTemplatedEmail(to, "password_reset", variables)
}

// SendTemplatedEmail sends an email using a template from the database
func (s *emailService) SendTemplatedEmail(to, templateName string, variables map[string]any) error {
	if s.templateService == nil {
		return fmt.Errorf("template service not initialized - use NewEmailServiceWithDB")
	}

	if variables == nil {
		variables = map[string]any{}
	}
	if _, set := variables["PlatformName"]; !set {
		variables["PlatformName"] = configServices.NewBrandingService(s.db).InstanceName()
	}
	subject, body, err := s.templateService.RenderTemplate(templateName, variables)
	if err != nil {
		return fmt.Errorf("failed to render template: %w", err)
	}

	return s.SendEmail(to, subject, body)
}
