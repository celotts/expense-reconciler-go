package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Puente IMAP ligero (solo librería estándar): lee correos UNSEEN de INBOX,
// extrae adjuntos XML/PDF/imagen y los envía a POST /api/inbound/email.
func main() {
	host := envOr("IMAP_HOST", "imap.gmail.com:993")
	user := os.Getenv("IMAP_USER")
	pass := os.Getenv("IMAP_PASS")
	inboundURL := envOr("INBOUND_URL", "http://localhost:8083/api/inbound/email")
	secret := os.Getenv("INBOUND_EMAIL_SECRET")
	tenantID := os.Getenv("INBOUND_TENANT_ID")
	batchID := os.Getenv("INBOUND_BATCH_ID")

	if user == "" || pass == "" || secret == "" || tenantID == "" || batchID == "" {
		log.Fatal("Faltan variables: IMAP_USER, IMAP_PASS, INBOUND_EMAIL_SECRET, INBOUND_TENANT_ID, INBOUND_BATCH_ID")
	}

	conn, err := tls.Dial("tcp", host, &tls.Config{MinVersion: tls.VersionTLS12})
	if err != nil {
		log.Fatalf("Error conectando a IMAP %s: %v", host, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))

	r := bufio.NewReader(conn)
	if _, err := r.ReadString('\n'); err != nil {
		log.Fatalf("Error leyendo saludo IMAP: %v", err)
	}

	send := func(tag, cmd string) ([]string, error) {
		if _, err := fmt.Fprintf(conn, "%s %s\r\n", tag, cmd); err != nil {
			return nil, err
		}
		var lines []string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return lines, err
			}
			lines = append(lines, line)
			if strings.HasPrefix(line, tag+" OK") {
				return lines, nil
			}
			if strings.HasPrefix(line, tag+" NO") || strings.HasPrefix(line, tag+" BAD") {
				return lines, fmt.Errorf("IMAP error: %s", strings.TrimSpace(line))
			}
		}
	}

	if _, err := send("A1", fmt.Sprintf(`LOGIN "%s" "%s"`, escapeIMAP(user), escapeIMAP(pass))); err != nil {
		log.Fatalf("Login IMAP falló: %v", err)
	}
	if _, err := send("A2", "SELECT INBOX"); err != nil {
		log.Fatalf("SELECT INBOX falló: %v", err)
	}
	searchLines, err := send("A3", "SEARCH UNSEEN")
	if err != nil {
		log.Fatalf("SEARCH UNSEEN falló: %v", err)
	}

	var ids []string
	for _, l := range searchLines {
		if strings.HasPrefix(l, "* SEARCH ") {
			fields := strings.Fields(strings.TrimPrefix(l, "* SEARCH "))
			ids = append(ids, fields...)
		}
	}
	log.Printf("Correos no leídos encontrados: %d", len(ids))

	for i, id := range ids {
		tag := fmt.Sprintf("F%d", i+1)
		rawMsg, err := fetchRFC822(conn, r, tag, id)
		if err != nil {
			log.Printf("Error leyendo mensaje %s: %v", id, err)
			continue
		}
		atts := extractAttachments(rawMsg)
		if len(atts) == 0 {
			continue
		}
		if err := postInbound(inboundURL, secret, tenantID, batchID, atts); err != nil {
			log.Printf("Error enviando adjuntos del mensaje %s: %v", id, err)
			continue
		}
		log.Printf("Mensaje %s: %d adjunto(s) enviados a %s", id, len(atts), inboundURL)
	}
	_, _ = send("A9", "LOGOUT")
}

type attachment struct {
	name string
	data []byte
}

func fetchRFC822(conn *tls.Conn, r *bufio.Reader, tag, id string) ([]byte, error) {
	if _, err := fmt.Fprintf(conn, "%s FETCH %s (RFC822)\r\n", tag, id); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	inBody := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(line, tag+" OK") {
			return buf.Bytes(), nil
		}
		if strings.HasPrefix(line, tag+" NO") || strings.HasPrefix(line, tag+" BAD") {
			return nil, fmt.Errorf("FETCH error: %s", strings.TrimSpace(line))
		}
		if !inBody {
			if strings.Contains(line, "RFC822 {") {
				inBody = true
			}
			continue
		}
		buf.WriteString(line)
	}
}

func extractAttachments(raw []byte) []attachment {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	ct := msg.Header.Get("Content-Type")
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		return nil
	}
	var out []attachment
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		name := p.FileName()
		if name == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".xml" && ext != ".pdf" && ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(p, 20<<20))
		if err != nil {
			continue
		}
		if strings.EqualFold(p.Header.Get("Content-Transfer-Encoding"), "base64") {
			if dec, derr := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(data), "\r\n", "")); derr == nil {
				data = dec
			}
		}
		out = append(out, attachment{name: name, data: data})
	}
	return out
}

func postInbound(url, secret, tenantID, batchID string, atts []attachment) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("tenant_id", tenantID)
	_ = mw.WriteField("batch_id", batchID)
	for _, a := range atts {
		fw, err := mw.CreateFormFile("files", a.name)
		if err != nil {
			return err
		}
		if _, err := fw.Write(a.data); err != nil {
			return err
		}
	}
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Inbound-Secret", secret)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func escapeIMAP(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}
