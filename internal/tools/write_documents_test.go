// write_documents_test.go tests write_documents.go's two document write
// tools, upload_document (Task 5) and update_document (Task 6) — the
// same template write_boxes_test.go already establishes: a narrow fake
// drives the client-resolution-free logic directly, and thin
// handler-level tests exercise the branches reachable without a real
// gangway/HTTP round trip.
//
// Mutations-Test-Pflicht (test-coverage-pflicht.md, homelab-management
// repo): upload_document gets Happy-Path + Duplicate + Invalid-base64 +
// Backend-error (4xx/5xx) + Network-error coverage. The duplicate case
// gets its own explicit counter-check
// (TestUploadDocumentFromServiceGegenprobeDuplikatAlsFehlerBehandeltWuerdeDenTestRotFaerben)
// proving the test would fail if ErrDuplicateDocument were wrongly
// treated as an error — the task brief's own required Gegenprobe. A
// second counter-check
// (TestUploadDocumentFromServiceGegenprobeRohesBase64StattDekodierterBytesWuerdeDenTestRotFaerben)
// proves the reader passed to Upload carries the DECODED bytes, not the
// base64 string itself.
//
// update_document (Task 6) gets Happy-Path (Title set) + Title-nil
// (patch/merge "leave unchanged") + Backend-error (4xx/5xx) +
// Network-error coverage — the same triad write.go's own
// TestUpdateContact... tests establish for update_contact, since
// update_document follows the identical Get/apply/Update patch/merge
// shape (write.go's own doc comment). TestUpdateDocumentTitleNilLaesstTitelUnveraendert
// is this task's own required Gegenprobe: it fails if Title==nil were
// mishandled as "clear the title" (a nil-pointer deref on
// applyDocumentTitlePatch) or "overwrite with the zero value" instead
// of "leave the current title alone".
package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/strausmann/go-fileee/fileee"

	"github.com/strausmann/fileee-mcp-server/internal/clientpool"
)

func TestUploadDocumentInputFeldlisteIstAbgeschlossen(t *testing.T) {
	want := []string{"Title", "ContentBase64"}
	got := fieldNames(uploadDocumentInput{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("uploadDocumentInput-Feldliste = %v, want %v", got, want)
	}
}

func TestUploadDocumentOutputFeldlisteIstAbgeschlossen(t *testing.T) {
	// KEIN Title-/Fremdtext-Feld hier — Title kommt aus diesem Aufruf
	// nie wieder heraus, siehe write_documents.go's eigenen
	// Package-Doc-Kommentar.
	want := []string{"ID", "IsDuplicate"}
	got := fieldNames(uploadDocumentOutput{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("uploadDocumentOutput-Feldliste = %v, want %v", got, want)
	}
}

func TestRegisterWriteToolsMeldetUploadDocumentAn(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "probe", Version: "0"}, nil)

	registerWriteTools(s, (*clientpool.Pool)(nil), ServerInfo{}, discardLogger())

	names := toolNamesOf(t, s)
	if !names[ToolUploadDocument] {
		t.Errorf("Werkzeug %q wurde nicht angemeldet", ToolUploadDocument)
	}
}

// TestUploadDocumentWerkzeugIstAlsSchreibendUndNichtIdempotentAnnotiert
// belegt den Auftrag woertlich: upload_document traegt
// ReadOnlyHint:false, DestructiveHint:false (additiv, legt neu an) und
// IdempotentHint:false.
func TestUploadDocumentWerkzeugIstAlsSchreibendUndNichtIdempotentAnnotiert(t *testing.T) {
	var found *mcp.Tool
	for _, tool := range registeredReadTools() {
		if tool.Name == ToolUploadDocument {
			found = tool
		}
	}
	if found == nil {
		t.Fatalf("Werkzeug %q wurde nicht angemeldet", ToolUploadDocument)
	}
	if found.Annotations == nil {
		t.Fatalf("Werkzeug %q hat keine Annotations", ToolUploadDocument)
	}
	if found.Annotations.ReadOnlyHint {
		t.Error("ReadOnlyHint = true, want false — upload_document schreibt")
	}
	if found.Annotations.DestructiveHint == nil || *found.Annotations.DestructiveHint {
		t.Errorf("DestructiveHint = %v, want a pointer to false", found.Annotations.DestructiveHint)
	}
	if found.Annotations.IdempotentHint {
		t.Error("IdempotentHint = true, want false")
	}
}

// fakeDocumentUploadService is documentUploadService's test double. It
// records the bytes it actually read from the reader it was handed
// (not the reader itself, which is only valid for one read) so a test
// can assert on the DECODED content, and the meta it received, without
// needing a real HTTP round trip.
type fakeDocumentUploadService struct {
	calledWithBytes []byte
	calledWithMeta  fileee.UploadMetadata
	called          bool
	result          *fileee.UploadResult
	err             error
}

func (f *fakeDocumentUploadService) Upload(_ context.Context, r io.Reader, meta fileee.UploadMetadata) (*fileee.UploadResult, error) {
	f.called = true
	f.calledWithMeta = meta
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	f.calledWithBytes = b
	return f.result, f.err
}

// TestUploadDocumentHappyPath is the task's own named case: base64
// content + Title → Upload is called with a reader over the DECODED
// bytes and UploadMetadata{Title}, the output carries the new
// document's ID and IsDuplicate:false.
func TestUploadDocumentHappyPath(t *testing.T) {
	service := &fakeDocumentUploadService{
		result: &fileee.UploadResult{Document: &fileee.Document{ID: "doc-new-1"}, IsDuplicate: false},
	}
	decoded := []byte("hello world, this is not really a pdf")
	in := uploadDocumentInput{Title: "Invoice März 2026"}

	result, out, err := uploadDocumentFromService(context.Background(), service, decoded, in)
	if err != nil {
		t.Fatalf("uploadDocumentFromService: %v", err)
	}

	if !service.called {
		t.Fatal("Upload wurde nicht aufgerufen")
	}
	if !bytes.Equal(service.calledWithBytes, decoded) {
		t.Errorf("Upload erhielt Bytes %q, want %q", service.calledWithBytes, decoded)
	}
	if service.calledWithMeta.Title != "Invoice März 2026" {
		t.Errorf("Upload erhielt Title = %q, want %q", service.calledWithMeta.Title, "Invoice März 2026")
	}
	if service.calledWithMeta.Document != nil {
		t.Errorf("Upload erhielt Document = %+v, want nil", service.calledWithMeta.Document)
	}

	if out.ID != "doc-new-1" {
		t.Errorf("out.ID = %q, want %q", out.ID, "doc-new-1")
	}
	if out.IsDuplicate {
		t.Error("out.IsDuplicate = true, want false — dies ist kein Duplikat-Fall")
	}

	if result == nil {
		t.Fatal("result ist nil, want ein leeres *mcp.CallToolResult{}")
	}
	if len(result.Content) != 0 {
		t.Errorf("Content hat %d Eintraege, want 0 — es gibt hier keinen fremdbestimmten Text zu rahmen", len(result.Content))
	}
}

// TestUploadDocumentDuplicate is the task's own named case: Upload
// returns fileee.ErrDuplicateDocument (with a non-nil Result, per
// go-fileee's own contract) → the output has IsDuplicate:true and the
// SERVER's document ID, and the call is reported as a SUCCESS (nil
// error) — a duplicate is a normal, informative outcome, not a failure.
func TestUploadDocumentDuplicate(t *testing.T) {
	service := &fakeDocumentUploadService{
		result: &fileee.UploadResult{Document: &fileee.Document{ID: "doc-existing-server-id"}, IsDuplicate: true},
		err:    fileee.ErrDuplicateDocument,
	}
	decoded := []byte("same file bytes as before")
	in := uploadDocumentInput{Title: "Invoice"}

	result, out, err := uploadDocumentFromService(context.Background(), service, decoded, in)
	if err != nil {
		t.Fatalf("uploadDocumentFromService: %v — ein Duplikat ist KEIN Fehler", err)
	}

	if out.ID != "doc-existing-server-id" {
		t.Errorf("out.ID = %q, want das SERVER-Dokument %q", out.ID, "doc-existing-server-id")
	}
	if !out.IsDuplicate {
		t.Error("out.IsDuplicate = false, want true")
	}
	if result == nil {
		t.Fatal("result ist nil, want ein leeres *mcp.CallToolResult{}")
	}
}

// TestUploadDocumentFromServiceGegenprobeDuplikatAlsFehlerBehandeltWuerdeDenTestRotFaerben
// is the task brief's own required counter-check: it directly asserts
// the property TestUploadDocumentDuplicate relies on (err == nil on a
// duplicate) using errors.Is against fileee.ErrDuplicateDocument, so a
// future edit that mistakenly starts treating the sentinel as a plain
// error (dropping the errors.Is branch in uploadDocumentFromService)
// fails THIS test for the specific reason "duplicate is not an error",
// not just incidentally via TestUploadDocumentDuplicate's broader
// assertions.
func TestUploadDocumentFromServiceGegenprobeDuplikatAlsFehlerBehandeltWuerdeDenTestRotFaerben(t *testing.T) {
	service := &fakeDocumentUploadService{
		result: &fileee.UploadResult{Document: &fileee.Document{ID: "doc-existing"}, IsDuplicate: true},
		err:    fileee.ErrDuplicateDocument,
	}

	_, _, err := uploadDocumentFromService(context.Background(), service, []byte("x"), uploadDocumentInput{Title: "t"})
	if errors.Is(err, fileee.ErrDuplicateDocument) {
		t.Fatal("uploadDocumentFromService gab ErrDuplicateDocument als eigenen Fehler zurueck — " +
			"ein Duplikat muss als Erfolg (IsDuplicate:true, nil error) behandelt werden, nicht als Fehler")
	}
	if err != nil {
		t.Fatalf("uploadDocumentFromService: %v, want nil (Duplikat ist kein Fehler)", err)
	}
}

// TestUploadDocumentFromServiceVertragsverletzungNilResultBeiDuplikatWirdFehlerStattPanic
// deckt einen defensiven Nil-Check ab, keinen heute erreichbaren
// Produktionspfad: go-fileee garantiert laut eigenem Doc-Kommentar auf
// Upload/UploadResult ("Result befüllen UND Fehler liefern"), dass res
// auch auf dem ErrDuplicateDocument-Pfad nicht nil ist — das
// fakeDocumentUploadService hier verletzt genau diesen Vertrag
// absichtlich (result:nil trotz ErrDuplicateDocument), um zu belegen,
// dass eine künftige, stille Vertragsverletzung von go-fileee einen
// gewöhnlichen Fehler zurückgibt statt den gesamten Prozess mit einem
// Nil-Pointer-Panic zu beenden (kein recover() im go-sdk-Dispatch,
// internal/jsonrpc2/conn.go handleAsync). Ohne den Nil-Check in
// uploadDocumentResult panickt dieser Test — das ist die geforderte
// Gegenprobe.
func TestUploadDocumentFromServiceVertragsverletzungNilResultBeiDuplikatWirdFehlerStattPanic(t *testing.T) {
	service := &fakeDocumentUploadService{
		result: nil, // Vertragsverletzung: go-fileee sollte hier nie nil liefern
		err:    fileee.ErrDuplicateDocument,
	}

	result, out, err := uploadDocumentFromService(context.Background(), service, []byte("x"), uploadDocumentInput{Title: "t"})
	if err == nil {
		t.Fatal("uploadDocumentFromService: err ist nil, want einen Fehler (res war nil)")
	}
	if !strings.Contains(err.Error(), string(ToolUploadDocument)) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUploadDocument)
	}
	if result != nil {
		t.Errorf("result = %+v, want nil bei einem Fehler", result)
	}
	if out != (uploadDocumentOutput{}) {
		t.Errorf("out = %+v, want die Nullwert-Struktur bei einem Fehler", out)
	}
}

// TestUploadDocumentFromServiceGegenprobeRohesBase64StattDekodierterBytesWuerdeDenTestRotFaerben
// proves uploadDocumentFromService's reader carries the caller's
// DECODED bytes, not the base64-encoded string itself — the second
// Gegenprobe the task brief calls for. A regression that accidentally
// passed the raw base64 text as the reader's content would fail this
// test, since the encoded and decoded forms differ for any non-trivial
// input.
func TestUploadDocumentFromServiceGegenprobeRohesBase64StattDekodierterBytesWuerdeDenTestRotFaerben(t *testing.T) {
	service := &fakeDocumentUploadService{
		result: &fileee.UploadResult{Document: &fileee.Document{ID: "doc-1"}, IsDuplicate: false},
	}
	raw := []byte("this is the plain file content, not base64 at all")

	_, _, err := uploadDocumentFromService(context.Background(), service, raw, uploadDocumentInput{Title: "t"})
	if err != nil {
		t.Fatalf("uploadDocumentFromService: %v", err)
	}

	if !bytes.Equal(service.calledWithBytes, raw) {
		t.Errorf("Upload erhielt %q, want die unveraenderten dekodierten Bytes %q — "+
			"ein Regression, das stattdessen den base64-Rohstring durchreicht, wuerde hier abweichen", service.calledWithBytes, raw)
	}
}

func TestUploadDocumentFromServiceWickeltEinenNetzwerkfehlerMitDemWerkzeugnamenEin(t *testing.T) {
	networkErr := errors.New("dial tcp: connection refused")
	service := &fakeDocumentUploadService{err: networkErr}

	_, out, err := uploadDocumentFromService(context.Background(), service, []byte("x"), uploadDocumentInput{Title: "t"})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !errors.Is(err, networkErr) {
		t.Errorf("Fehler wickelt %v nicht ein, bekam: %v", networkErr, err)
	}
	if !strings.Contains(err.Error(), ToolUploadDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUploadDocument)
	}
	if (out != uploadDocumentOutput{}) {
		t.Errorf("out = %+v, want den Nullwert — kein Teilerfolg bei einem gescheiterten Upload", out)
	}
}

func TestUploadDocumentFromServiceWickeltEinenGegenseitenFehlerMitDemWerkzeugnamenEin(t *testing.T) {
	backendErr := &fileee.APIError{HTTPStatus: 422, Code: "INVALID", Message: "unsupported file type"}
	service := &fakeDocumentUploadService{err: backendErr}

	_, out, err := uploadDocumentFromService(context.Background(), service, []byte("x"), uploadDocumentInput{Title: "t"})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !errors.Is(err, backendErr) {
		t.Errorf("Fehler wickelt %v nicht ein, bekam: %v", backendErr, err)
	}
	if !strings.Contains(err.Error(), ToolUploadDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUploadDocument)
	}
	if (out != uploadDocumentOutput{}) {
		t.Errorf("out = %+v, want den Nullwert — Upload scheiterte, kein Teilerfolg zu behaupten", out)
	}
}

// TestUploadDocumentHandlerLehntUngueltigesBase64OhneNetzwerkzugriffAb
// is the task's own third named case: invalid base64 → a clear input
// error before any Upload call — tested at the HANDLER level (nil
// *clientpool.Pool, no fake service reachable at all) since the decode
// happens before clientFor, the same "reachable without a real
// gangway/HTTP round trip" pattern every other handler-level
// pre-clientFor test in this package uses.
func TestUploadDocumentHandlerLehntUngueltigesBase64OhneNetzwerkzugriffAb(t *testing.T) {
	handler := uploadDocumentHandler(nil, defaultTestMaxUploadBytes, discardLogger())

	_, _, err := handler(context.Background(), nil, uploadDocumentInput{Title: "t", ContentBase64: "not valid base64!!"})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !strings.Contains(err.Error(), ToolUploadDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUploadDocument)
	}
	if !strings.Contains(err.Error(), "base64") {
		t.Errorf("Fehlermeldung %q nennt nicht, dass contentBase64 ungueltig war", err.Error())
	}
}

// TestUploadDocumentHandlerLaesstGueltigesBase64BisZuClientForDurch is
// the Gegenprobe to the previous test — the same pattern
// TestAddBoxDocumentHandlerLaesstGueltigeEingabenBisZuClientForDurch
// establishes (write_boxes_test.go): valid base64 content must NOT be
// rejected by the pre-clientFor decode check — the error it does get
// (clientFor failing without a verified identity in ctx) must not
// mention base64 at all.
func TestUploadDocumentHandlerLaesstGueltigesBase64BisZuClientForDurch(t *testing.T) {
	handler := uploadDocumentHandler(nil, defaultTestMaxUploadBytes, discardLogger())

	validBase64 := "aGVsbG8gd29ybGQ=" // "hello world"
	_, _, err := handler(context.Background(), nil, uploadDocumentInput{Title: "t", ContentBase64: validBase64})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus (clientFor ohne verifizierte Identitaet muss scheitern)")
	}
	if strings.Contains(err.Error(), "base64") {
		t.Errorf("gueltiges base64 wurde faelschlich als ungueltig abgewiesen: %v", err)
	}
}

// defaultTestMaxUploadBytes is a stand-in for config.go's own
// FILEEE_MAX_UPLOAD_BYTES default (2<<20, 2 MiB — config.go, LoadConfig)
// for handler-level tests that exercise something OTHER than the size
// limit itself and just need a ceiling generous enough to never
// interfere (every ContentBase64 value used in this package's existing
// tests is a handful of bytes).
const defaultTestMaxUploadBytes = 2 << 20

// TestBase64EncodedLenForMatchesStdEncodingsOwnLength is a direct,
// table-driven check of base64EncodedLenFor's own formula against
// base64.StdEncoding.EncodedLen (the standard library's own, trusted
// implementation of the same computation) across a block boundary (0
// through 7 raw bytes covers every remainder mod 3 twice over) — this
// package's own size-gate math is only as sound as this formula is, so
// it is checked directly rather than only indirectly through the
// handler-level tests below.
func TestBase64EncodedLenForMatchesStdEncodingsOwnLength(t *testing.T) {
	for n := int64(0); n <= 7; n++ {
		got := base64EncodedLenFor(n)
		want := int64(base64.StdEncoding.EncodedLen(int(n)))
		if got != want {
			t.Errorf("base64EncodedLenFor(%d) = %d, want %d (base64.StdEncoding.EncodedLen)", n, got, want)
		}
	}
}

// TestBase64EncodedLenForSaettigtStattUeberzulaufenBeiSehrGrossemLimit
// belegt den Overflow-Fund (Review, 23.08.2026): FILEEE_MAX_UPLOAD_BYTES
// (config.go, intWert) akzeptiert JEDEN nicht-negativen int64-Wert, bis
// math.MaxInt64. Mit der urspruenglichen Formel ((n+2)/3)*4 lief bereits
// n+2 bei einem n nahe math.MaxInt64 ueber int64 hinaus und kippte in
// einen negativen Zwischenwert — die berechnete Obergrenze war dann
// NEGATIV, und uploadDocumentHandler haette jeden nicht-leeren Upload
// als "zu gross" abgelehnt, obwohl er weit unter dem konfigurierten
// Limit lag.
//
// Der Test prueft direkt an der Grenze (math.MaxInt64 selbst, wo n+2 in
// der alten Formel ueberlief) zwei Dinge: die Obergrenze ist POSITIV,
// und sie ist >= dem Eingabewert n selbst — beides zusammen ist genau
// die Eigenschaft, die base64EncodedLenFor's eigener Doc-Kommentar
// zusichert ("jeder String, dessen Laenge diese Obergrenze
// ueberschreitet, dekodiert garantiert zu mehr als n Bytes"). Eine
// negative oder kleinere-als-n Obergrenze wuerde diese Zusicherung
// verletzen und uploadDocumentHandler's Groessenpruefung kaputt machen.
//
// Gegenprobe (Kommentar, nicht ausfuehrbar, da die alte Formel entfernt
// wurde): mit der alten Formel ((n+2)/3)*4 wird dieser Test ROT — bei
// n=math.MaxInt64 lief n+2 in int64 ueber und lieferte eine negative
// Obergrenze, die die Test-Bedingung "Obergrenze > 0" verletzt.
func TestBase64EncodedLenForSaettigtStattUeberzulaufenBeiSehrGrossemLimit(t *testing.T) {
	for _, n := range []int64{math.MaxInt64 - 2, math.MaxInt64 - 1, math.MaxInt64} {
		got := base64EncodedLenFor(n)
		if got <= 0 {
			t.Errorf("base64EncodedLenFor(%d) = %d, wollte eine POSITIVE Obergrenze (alte Formel ((n+2)/3)*4 lief hier ueber und lieferte einen negativen Wert)", n, got)
		}
		if got < n {
			t.Errorf("base64EncodedLenFor(%d) = %d, wollte eine Obergrenze >= dem Eingabewert selbst (base64 kann ein Byte nie kuerzer kodieren als es lang ist)", n, got)
		}
	}
}

// TestBase64EncodedLenForSaettigtAufMaxInt64WennBlocksMalVierUeberliefe
// belegt die zweite Ueberlaufstelle in base64EncodedLenFor: NACH der in
// TestBase64EncodedLenForSaettigtStattUeberzulaufenBeiSehrGrossemLimit
// belegten Korrektur von n+2 kann blocks*4 selbst noch ueberlaufen (ein
// n nahe math.MaxInt64 ergibt blocks nahe math.MaxInt64/3, und blocks*4
// > math.MaxInt64). Der Saettigungs-Zweig (blocks > math.MaxInt64/4 →
// math.MaxInt64) faengt genau das ab — dieser Test prueft direkt, dass
// das Ergebnis exakt math.MaxInt64 ist, nicht ein durch Ueberlauf
// entstandener negativer Wert.
func TestBase64EncodedLenForSaettigtAufMaxInt64WennBlocksMalVierUeberliefe(t *testing.T) {
	if got := base64EncodedLenFor(math.MaxInt64); got != math.MaxInt64 {
		t.Errorf("base64EncodedLenFor(math.MaxInt64) = %d, want %d (math.MaxInt64) — blocks*4 haette hier ohne Saettigung ueberlaufen", got, int64(math.MaxInt64))
	}
}

// TestUploadDocumentHandlerLehntZuGrosseKodierteLaengeVorDemDekodierenAb
// is this task's own required first named case: a caller-supplied
// ContentBase64 whose ENCODED length alone already proves the decoded
// content would exceed the configured limit is rejected before
// base64.StdEncoding.DecodeString is ever called on it. The counter-
// check baked into this same test (not a separate one): the oversized
// string here is NOT valid base64 at all (repeated non-base64
// characters) — if the encoded-length gate did not run first, decoding
// would fail instead, and the error would mention "base64", not size.
// A size-specific error therefore proves the length gate fired before
// the decode was ever attempted.
func TestUploadDocumentHandlerLehntZuGrosseKodierteLaengeVorDemDekodierenAb(t *testing.T) {
	const limit = int64(10) // bytes, decoded
	handler := uploadDocumentHandler(nil, limit, discardLogger())

	// 64 "!" characters: not valid base64 (not in the base64 alphabet),
	// but far longer than base64EncodedLenFor(10) = 16 — long enough
	// that the length gate must reject it on length alone.
	oversizedGarbage := strings.Repeat("!", 64)

	_, _, err := handler(context.Background(), nil, uploadDocumentInput{Title: "t", ContentBase64: oversizedGarbage})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !strings.Contains(err.Error(), ToolUploadDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUploadDocument)
	}
	if strings.Contains(err.Error(), "not valid base64") {
		t.Errorf("Fehlermeldung %q ist eine base64-Fehlermeldung — die Groessenpruefung haette VOR dem Dekodieren greifen muessen: %v", err.Error(), err)
	}
	if !strings.Contains(err.Error(), "too large") {
		t.Errorf("Fehlermeldung %q nennt nicht, dass die Eingabe zu gross war", err.Error())
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("%d", limit)) {
		t.Errorf("Fehlermeldung %q nennt nicht das konfigurierte Limit %d", err.Error(), limit)
	}
}

// TestUploadDocumentHandlerLehntZuGrosseDekodierteBytesAb is this
// task's own required second named case: content whose ENCODED length
// alone does not yet prove a violation (it decodes without error) but
// whose DECODED byte count exceeds the limit — knapp UEBER dem Limit,
// as the task brief requires. This proves the second, exact gate (on
// len(decoded)) fires even when the first, conservative gate
// (base64EncodedLenFor) let the string through.
func TestUploadDocumentHandlerLehntZuGrosseDekodierteBytesAb(t *testing.T) {
	const limit = int64(10) // bytes, decoded
	handler := uploadDocumentHandler(nil, limit, discardLogger())

	// 11 raw bytes -> one over the limit. Its encoded length,
	// base64EncodedLenFor(11) = 16, equals base64EncodedLenFor(10) = 16
	// (11 and 10 share the same padded 4-byte block count), so the
	// first gate lets it through and only the decoded-byte check can
	// catch it.
	tooLarge := bytes.Repeat([]byte("x"), int(limit)+1)
	encoded := base64.StdEncoding.EncodeToString(tooLarge)
	if base64EncodedLenFor(limit) != base64EncodedLenFor(limit+1) {
		t.Fatalf("Testannahme verletzt: base64EncodedLenFor(%d)=%d != base64EncodedLenFor(%d)=%d — die erste Pruefung wuerde diesen Fall schon abfangen, der Test belegt dann nicht die zweite Pruefung", limit, base64EncodedLenFor(limit), limit+1, base64EncodedLenFor(limit+1))
	}

	_, _, err := handler(context.Background(), nil, uploadDocumentInput{Title: "t", ContentBase64: encoded})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !strings.Contains(err.Error(), ToolUploadDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUploadDocument)
	}
	if !strings.Contains(err.Error(), "decodes to") {
		t.Errorf("Fehlermeldung %q nennt nicht die dekodierte Groesse", err.Error())
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("%d", limit)) {
		t.Errorf("Fehlermeldung %q nennt nicht das konfigurierte Limit %d", err.Error(), limit)
	}
}

// TestUploadDocumentHandlerLaesstBytesKnappUnterDemLimitBisZuClientForDurch
// is this task's own required third named case, and the Gegenprobe to
// the two rejection tests above: content knapp UNTER dem Limit must
// NOT be rejected by either size gate — it must reach clientFor (which
// then fails for its own, unrelated reason: no verified identity in
// ctx). The error must mention neither "base64" nor "too large" nor
// "decodes to".
func TestUploadDocumentHandlerLaesstBytesKnappUnterDemLimitBisZuClientForDurch(t *testing.T) {
	const limit = int64(10) // bytes, decoded
	handler := uploadDocumentHandler(nil, limit, discardLogger())

	justUnderLimit := bytes.Repeat([]byte("x"), int(limit)-1)
	encoded := base64.StdEncoding.EncodeToString(justUnderLimit)

	_, _, err := handler(context.Background(), nil, uploadDocumentInput{Title: "t", ContentBase64: encoded})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus (clientFor ohne verifizierte Identitaet muss scheitern)")
	}
	for _, mustNotContain := range []string{"base64", "too large", "decodes to"} {
		if strings.Contains(err.Error(), mustNotContain) {
			t.Errorf("Inhalt unter dem Limit wurde faelschlich als zu gross/ungueltig abgewiesen (Fehlermeldung enthaelt %q): %v", mustNotContain, err)
		}
	}
}

// TestUploadDocumentHandlerLehntJedenUploadAbWennLimitNullIst belegt die
// im Doc-Kommentar von uploadDocumentHandler getroffene Entscheidung:
// FILEEE_MAX_UPLOAD_BYTES=0 bedeutet NICHT "unbegrenzt" (anders als es
// ohne diesen Test stillschweigend spaeter angenommen werden koennte),
// sondern wird wie jede andere Obergrenze durchgesetzt — jeder nicht
// selbst leere Upload wird abgelehnt.
func TestUploadDocumentHandlerLehntJedenUploadAbWennLimitNullIst(t *testing.T) {
	handler := uploadDocumentHandler(nil, 0, discardLogger())

	encoded := base64.StdEncoding.EncodeToString([]byte("x"))
	_, _, err := handler(context.Background(), nil, uploadDocumentInput{Title: "t", ContentBase64: encoded})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus — Limit 0 muss jeden nicht-leeren Upload ablehnen")
	}
	if !strings.Contains(err.Error(), "0") {
		t.Errorf("Fehlermeldung %q nennt nicht das Limit 0", err.Error())
	}
}

func TestUpdateDocumentInputFeldlisteIstAbgeschlossen(t *testing.T) {
	want := []string{"ID", "Title", "Read", "Reviewed"}
	got := fieldNames(updateDocumentInput{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("updateDocumentInput-Feldliste = %v, want %v", got, want)
	}
}

func TestUpdateDocumentOutputFeldlisteIstAbgeschlossen(t *testing.T) {
	// KEIN Title-/Fremdtext-Feld hier — der neue Titel landet
	// ausschliesslich gerahmt in CallToolResult.Content (siehe
	// TestUpdateDocumentPatchMerge unten), nie strukturiert in
	// CallToolResult.StructuredContent.
	// Einzige Ausnahme: das eingebettete untrustedTextField (ADR-0021) —
	// es trägt den Titel ausschliesslich gerahmt.
	want := []string{"untrustedTextField", "ID", "Read", "Reviewed"}
	got := fieldNames(updateDocumentOutput{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("updateDocumentOutput-Feldliste = %v, want %v", got, want)
	}
}

func TestRegisterWriteToolsMeldetUpdateDocumentAn(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "probe", Version: "0"}, nil)

	registerWriteTools(s, (*clientpool.Pool)(nil), ServerInfo{}, discardLogger())

	names := toolNamesOf(t, s)
	if !names[ToolUpdateDocument] {
		t.Errorf("Werkzeug %q wurde nicht angemeldet", ToolUpdateDocument)
	}
}

// TestUpdateDocumentWerkzeugIstAlsSchreibendUndDestruktivAnnotiert belegt
// den Auftrag woertlich: update_document traegt ReadOnlyHint:false (es
// ist KEIN Lesewerkzeug), DestructiveHint:true (ein Update kann den
// bestehenden Titel ueberschreiben) und IdempotentHint:true (derselbe
// Patch zweimal angewendet aendert das Dokument kein zweites Mal).
func TestUpdateDocumentWerkzeugIstAlsSchreibendUndDestruktivAnnotiert(t *testing.T) {
	var found *mcp.Tool
	for _, tool := range registeredReadTools() {
		if tool.Name == ToolUpdateDocument {
			found = tool
		}
	}
	if found == nil {
		t.Fatalf("Werkzeug %q wurde nicht angemeldet", ToolUpdateDocument)
	}
	if found.Annotations == nil {
		t.Fatalf("Werkzeug %q hat keine Annotations", ToolUpdateDocument)
	}
	if found.Annotations.Title != "Update document" {
		t.Errorf("Title = %q, want %q", found.Annotations.Title, "Update document")
	}
	if found.Annotations.ReadOnlyHint {
		t.Error("ReadOnlyHint = true, want false — update_document schreibt")
	}
	if found.Annotations.DestructiveHint == nil || !*found.Annotations.DestructiveHint {
		t.Errorf("DestructiveHint = %v, want a pointer to true — ein Update kann den bestehenden Titel ueberschreiben",
			found.Annotations.DestructiveHint)
	}
	if !found.Annotations.IdempotentHint {
		t.Error("IdempotentHint = false, want true — derselbe Patch zweimal aendert nichts zusaetzlich")
	}
}

// fakeDocumentUpdateService is documentUpdateService's test double — the
// same shape fakeContactWriteService establishes (write_test.go) for
// update_contact.
type fakeDocumentUpdateService struct {
	getCalled bool
	getResult *fileee.Document
	getErr    error

	updateCalledWith *fileee.Document
	updateResult     *fileee.Document
	updateErr        error
}

func (f *fakeDocumentUpdateService) Get(_ context.Context, _ string) (*fileee.Document, error) {
	f.getCalled = true
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.getResult == nil {
		return &fileee.Document{}, nil
	}
	// A copy, not the fixture's own pointer — the same reasoning
	// fakeContactWriteService's own Get gives (write_test.go): a real
	// HTTP round trip hands back a freshly decoded value too, and
	// applyDocumentTitlePatch mutating a shared fixture pointer would
	// make later assertions on getResult itself unreliable.
	cp := *f.getResult
	return &cp, nil
}

func (f *fakeDocumentUpdateService) Update(_ context.Context, doc *fileee.Document) (*fileee.Document, error) {
	f.updateCalledWith = doc
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	if f.updateResult != nil {
		return f.updateResult, nil
	}
	return doc, nil
}

// TestApplyDocumentTitlePatchAendertTitelNurWennGesetzt prueft die
// Merge-Logik isoliert von jedem Backend-Aufruf: ein Patch ohne
// gesetztes Title-Feld darf den bestehenden Titel nicht anfassen, ein
// Patch mit gesetztem Title-Feld muss ihn aendern.
func TestApplyDocumentTitlePatchAendertTitelNurWennGesetzt(t *testing.T) {
	cur := &fileee.Document{ID: "doc-1", Attributes: fileee.DocumentAttributes{Title: "Alt"}}

	applyDocumentTitlePatch(cur, updateDocumentInput{ID: "doc-1"})
	if cur.Attributes.Title != "Alt" {
		t.Errorf("Title = %q nach Patch ohne gesetztes Feld, want unveraendert %q", cur.Attributes.Title, "Alt")
	}

	applyDocumentTitlePatch(cur, updateDocumentInput{ID: "doc-1", Title: ptr("Neu")})
	if cur.Attributes.Title != "Neu" {
		t.Errorf("Title = %q nach Patch mit gesetztem Feld, want %q", cur.Attributes.Title, "Neu")
	}
}

// TestUpdateDocumentPatchMerge is the task's own named case: Title set
// → Get loads the current document, Update receives the merged
// document carrying the NEW title, the output carries the ID, and the
// new title appears — framed, in CallToolResult.Content, exactly the
// way TestUpdateContactPatchMerge (write_test.go) already proves for a
// contact's display name, NEVER as a field of the returned
// updateDocumentOutput.
func TestUpdateDocumentPatchMerge(t *testing.T) {
	service := &fakeDocumentUpdateService{
		getResult:    &fileee.Document{ID: "doc-1", Attributes: fileee.DocumentAttributes{Title: "Alter Titel"}},
		updateResult: &fileee.Document{ID: "doc-1", Attributes: fileee.DocumentAttributes{Title: "Neuer Titel"}},
	}
	in := updateDocumentInput{ID: "doc-1", Title: ptr("Neuer Titel")}

	result, out, err := updateDocumentFromService(context.Background(), service, in)
	if err != nil {
		t.Fatalf("updateDocumentFromService: %v", err)
	}

	if !service.getCalled {
		t.Error("Get wurde nicht aufgerufen — Patch/Merge braucht das aktuelle Dokument zuerst")
	}
	if service.updateCalledWith == nil {
		t.Fatal("Update wurde nicht aufgerufen")
	}
	if service.updateCalledWith.Attributes.Title != "Neuer Titel" {
		t.Errorf("Update erhielt Title = %q, want %q (die angeforderte Aenderung)",
			service.updateCalledWith.Attributes.Title, "Neuer Titel")
	}

	if out.ID != "doc-1" {
		t.Errorf("out.ID = %q, want %q", out.ID, "doc-1")
	}
	// Struktur-Teil (CallToolResult.StructuredContent) bleibt frei vom
	// fremdbestimmten Titel — dieselbe Pruefung wie
	// TestUpdateContactPatchMerge (write_test.go) fuer den Anzeigenamen.
	if strings.Contains(fmt.Sprint(withoutFrame(out)), "Neuer Titel") {
		t.Errorf("out = %+v enthaelt den fremdbestimmten Titel ungerahmt — der gehoert "+
			"nie UNGERAHMT in StructuredContent — gerahmt steht er nur in untrustedText (ADR-0021)", out)
	}

	if len(result.Content) != 2 {
		t.Fatalf("Content hat %d Eintraege, want 2 (JSON, framed text)", len(result.Content))
	}
	text, ok := result.Content[1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("Content[0] ist %T, want *mcp.TextContent", result.Content[1])
	}
	if !strings.Contains(text.Text, "Neuer Titel") {
		t.Errorf("Content enthaelt nicht den neuen Titel %q: %q", "Neuer Titel", text.Text)
	}
	if !strings.Contains(text.Text, "<untrusted_external_content") {
		t.Errorf("Content ist nicht als fremdbestimmter Text gerahmt (ADR-0013): %q", text.Text)
	}
}

// TestUpdateDocumentTitleNilLaesstTitelUnveraendert is this task's own
// required Gegenprobe: Title == nil (der Aufrufer setzt das Feld gar
// nicht) darf den bestehenden Titel NICHT anfassen — weder loeschen
// noch mit einem leeren Wert ueberschreiben. Update wird trotzdem
// aufgerufen, dieselbe Semantik wie updateContactFromService (write.go)
// sie fuer einen Patch ohne gesetzte Felder etabliert: der Aufruf
// short-circuited nicht auf "nichts zu tun", er sendet den (in diesem
// Fall unveraenderten) Ausgangszustand zurueck.
func TestUpdateDocumentTitleNilLaesstTitelUnveraendert(t *testing.T) {
	service := &fakeDocumentUpdateService{
		getResult: &fileee.Document{ID: "doc-1", Attributes: fileee.DocumentAttributes{Title: "Bestehender Titel"}},
	}
	in := updateDocumentInput{ID: "doc-1"} // Title bewusst nicht gesetzt

	result, out, err := updateDocumentFromService(context.Background(), service, in)
	if err != nil {
		t.Fatalf("updateDocumentFromService: %v", err)
	}

	if !service.getCalled {
		t.Error("Get wurde nicht aufgerufen")
	}
	if service.updateCalledWith == nil {
		t.Fatal("Update wurde nicht aufgerufen — dieselbe Semantik wie update_contact: auch ohne " +
			"gesetztes Patch-Feld wird Update aufgerufen (write.go, updateContactFromService)")
	}
	if service.updateCalledWith.Attributes.Title != "Bestehender Titel" {
		t.Errorf("Update erhielt Title = %q, want unveraendert %q — ein Title==nil-Patch darf den "+
			"bestehenden Titel nicht anfassen", service.updateCalledWith.Attributes.Title, "Bestehender Titel")
	}

	if out.ID != "doc-1" {
		t.Errorf("out.ID = %q, want %q", out.ID, "doc-1")
	}

	if len(result.Content) != 2 {
		t.Fatalf("Content hat %d Eintraege, want 2 (JSON, framed text)", len(result.Content))
	}
	text, ok := result.Content[1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("Content[0] ist %T, want *mcp.TextContent", result.Content[1])
	}
	if !strings.Contains(text.Text, "Bestehender Titel") {
		t.Errorf("Content enthaelt nicht den unveraenderten Titel %q: %q", "Bestehender Titel", text.Text)
	}
}

// TestUpdateDocumentFromServiceWickeltEinenNetzwerkfehlerBeimLadenMitDemWerkzeugnamenEin
// ist die Network-Error-Haelfte der Mutations-Test-Pflicht: Get selbst
// scheitert, Update wird gar nicht erst aufgerufen — der Ausgangszustand
// des Dokuments bleibt unangetastet.
func TestUpdateDocumentFromServiceWickeltEinenNetzwerkfehlerBeimLadenMitDemWerkzeugnamenEin(t *testing.T) {
	networkErr := errors.New("dial tcp: connection refused")
	service := &fakeDocumentUpdateService{getErr: networkErr}

	_, out, err := updateDocumentFromService(context.Background(), service, updateDocumentInput{ID: "doc-1"})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !errors.Is(err, networkErr) {
		t.Errorf("Fehler wickelt %v nicht ein, bekam: %v", networkErr, err)
	}
	if !strings.Contains(err.Error(), ToolUpdateDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUpdateDocument)
	}
	if service.updateCalledWith != nil {
		t.Error("Update wurde aufgerufen, obwohl Get bereits scheiterte — keine Mutation ohne geladenen Ausgangszustand")
	}
	if (out != updateDocumentOutput{}) {
		t.Errorf("out = %+v, want den Nullwert — kein Teilerfolg bei einem gescheiterten Get", out)
	}
}

// TestUpdateDocumentFromServiceWickeltEinenGegenseitenFehlerBeimSpeichernMitDemWerkzeugnamenEin
// ist die Backend-error(4xx/5xx)-Haelfte: Get liefert das aktuelle
// Dokument, Update scheitert an der Gegenseite (fileee.APIError). Der
// Auftrag ist eindeutig: "no partial-state claim" — das Ergebnis
// behauptet an keiner Stelle, der Titel sei (teilweise) geaendert
// worden.
func TestUpdateDocumentFromServiceWickeltEinenGegenseitenFehlerBeimSpeichernMitDemWerkzeugnamenEin(t *testing.T) {
	backendErr := &fileee.APIError{HTTPStatus: 409, Code: "CONFLICT", Message: "version mismatch"}
	service := &fakeDocumentUpdateService{
		getResult: &fileee.Document{ID: "doc-1", Attributes: fileee.DocumentAttributes{Title: "Titel"}},
		updateErr: backendErr,
	}

	_, out, err := updateDocumentFromService(context.Background(), service, updateDocumentInput{ID: "doc-1", Title: ptr("Neu")})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !errors.Is(err, backendErr) {
		t.Errorf("Fehler wickelt %v nicht ein, bekam: %v", backendErr, err)
	}
	if !strings.Contains(err.Error(), ToolUpdateDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUpdateDocument)
	}
	if !service.getCalled {
		t.Error("Get wurde nicht aufgerufen")
	}
	if service.updateCalledWith == nil {
		t.Fatal("Update wurde nicht aufgerufen, obwohl Get erfolgreich war")
	}
	if (out != updateDocumentOutput{}) {
		t.Errorf("out = %+v, want den Nullwert — Update scheiterte, kein Teilerfolg zu behaupten", out)
	}
}

func TestUpdateDocumentHandlerLehntEineLeereKennungOhneNetzwerkzugriffAb(t *testing.T) {
	handler := updateDocumentHandler(nil, discardLogger())

	_, _, err := handler(context.Background(), nil, updateDocumentInput{ID: "  "})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus")
	}
	if !strings.Contains(err.Error(), ToolUpdateDocument) {
		t.Errorf("Fehlermeldung %q enthaelt nicht den Werkzeugnamen %q", err.Error(), ToolUpdateDocument)
	}
}

// TestUpdateDocumentHandlerLaesstEineGueltigeKennungBisZuClientForDurch is
// the Gegenprobe to the previous test — the same pattern
// TestUploadDocumentHandlerLaesstGueltigesBase64BisZuClientForDurch
// establishes above: a valid (non-empty) ID must NOT be rejected by the
// pre-clientFor empty-ID check — the error it does get (clientFor
// failing without a verified identity in ctx) must not mention "id" at
// all, only that no identity was found.
func TestUpdateDocumentHandlerLaesstEineGueltigeKennungBisZuClientForDurch(t *testing.T) {
	handler := updateDocumentHandler(nil, discardLogger())

	_, _, err := handler(context.Background(), nil, updateDocumentInput{ID: "doc-1"})
	if err == nil {
		t.Fatal("erwarteter Fehler blieb aus (clientFor ohne verifizierte Identitaet muss scheitern)")
	}
	if strings.Contains(err.Error(), "must not be empty") {
		t.Errorf("eine gueltige Kennung wurde faelschlich als leer abgewiesen: %v", err)
	}
	if !strings.Contains(err.Error(), "no verified identity") {
		t.Errorf("Fehlermeldung %q nennt nicht, dass keine verifizierte Identitaet im Kontext war", err.Error())
	}
}

func TestUpdateDocumentPatchReadAndReviewed(t *testing.T) {
	f := false
	tr := true
	service := &fakeDocumentUpdateService{
		getResult: &fileee.Document{
			ID: "doc-1",
			Attributes: fileee.DocumentAttributes{
				Title:    "Rechnung",
				Read:     &f,
				Reviewed: &f,
			},
		},
	}

	_, out, err := updateDocumentFromService(context.Background(), service, updateDocumentInput{
		ID:       "doc-1",
		Read:     &tr,
		Reviewed: &tr,
	})
	if err != nil {
		t.Fatalf("updateDocumentFromService: %v", err)
	}
	if service.updateCalledWith.Attributes.Title != "Rechnung" {
		t.Errorf("Title changed unexpectedly to %q", service.updateCalledWith.Attributes.Title)
	}
	if service.updateCalledWith.Attributes.Read == nil || !*service.updateCalledWith.Attributes.Read {
		t.Errorf("Read = %v, want true", service.updateCalledWith.Attributes.Read)
	}
	if service.updateCalledWith.Attributes.Reviewed == nil || !*service.updateCalledWith.Attributes.Reviewed {
		t.Errorf("Reviewed = %v, want true", service.updateCalledWith.Attributes.Reviewed)
	}
	if out.Read == nil || !*out.Read || out.Reviewed == nil || !*out.Reviewed {
		t.Errorf("out = %+v, want Read=true and Reviewed=true", out)
	}
}

func TestArchiveDocumentsInputAndOutputFeldliste(t *testing.T) {
	if got, want := fieldNames(archiveDocumentsInput{}), []string{"IDs", "Archived"}; !reflect.DeepEqual(got, want) {
		t.Errorf("archiveDocumentsInput = %v, want %v", got, want)
	}
	if got, want := fieldNames(archiveDocumentsOutput{}), []string{"Archived", "UpdatedIDs", "AlreadyInState", "Failed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("archiveDocumentsOutput = %v, want %v", got, want)
	}
}

func TestArchiveDocumentsWerkzeugAnnotations(t *testing.T) {
	var found *mcp.Tool
	for _, tool := range registeredReadTools() {
		if tool.Name == ToolArchiveDocuments {
			found = tool
		}
	}
	if found == nil {
		t.Fatalf("Werkzeug %q wurde nicht angemeldet", ToolArchiveDocuments)
	}
	if found.Annotations == nil {
		t.Fatalf("Werkzeug %q hat keine Annotations", ToolArchiveDocuments)
	}
	if found.Annotations.Title != "Archive documents" {
		t.Errorf("Title = %q, want %q", found.Annotations.Title, "Archive documents")
	}
	if found.Annotations.ReadOnlyHint {
		t.Error("ReadOnlyHint = true, want false")
	}
	if found.Annotations.DestructiveHint == nil || !*found.Annotations.DestructiveHint {
		t.Errorf("DestructiveHint = %v, want true", found.Annotations.DestructiveHint)
	}
	if !found.Annotations.IdempotentHint {
		t.Error("IdempotentHint = false, want true")
	}
}

type fakeBatchDocumentUpdateService struct {
	docs        map[string]*fileee.Document
	getErrByID  map[string]error
	updErrByID  map[string]error
	updatedIDs  []string
	getCallsFor []string
}

func (f *fakeBatchDocumentUpdateService) Get(_ context.Context, id string) (*fileee.Document, error) {
	f.getCallsFor = append(f.getCallsFor, id)
	if err, ok := f.getErrByID[id]; ok {
		return nil, err
	}
	doc, ok := f.docs[id]
	if !ok {
		return nil, fileee.ErrNotFound
	}
	cp := *doc
	return &cp, nil
}

func (f *fakeBatchDocumentUpdateService) Update(_ context.Context, doc *fileee.Document) (*fileee.Document, error) {
	if err, ok := f.updErrByID[doc.ID]; ok {
		return nil, err
	}
	f.updatedIDs = append(f.updatedIDs, doc.ID)
	f.docs[doc.ID] = doc
	return doc, nil
}

func TestArchiveDocumentsFromService(t *testing.T) {
	f := false
	tr := true
	svc := &fakeBatchDocumentUpdateService{
		docs: map[string]*fileee.Document{
			"d1": {ID: "d1", Attributes: fileee.DocumentAttributes{Read: &f}},
			"d2": {ID: "d2", Attributes: fileee.DocumentAttributes{Read: &tr}},
			"d3": {ID: "d3", Attributes: fileee.DocumentAttributes{Read: &f}},
			"d4": {ID: "d4", Attributes: fileee.DocumentAttributes{Read: &f}},
		},
		getErrByID: map[string]error{
			"d3": &fileee.APIError{HTTPStatus: 404, Code: "NOT_FOUND", Message: "secret backend message"},
		},
		updErrByID: map[string]error{
			"d4": errors.New("dial tcp: timeout"),
		},
	}

	_, out, err := archiveDocumentsFromService(context.Background(), svc, archiveDocumentsInput{
		IDs: []string{"d1", "d1", "d2", "d3", "d4"},
	})
	if err != nil {
		t.Fatalf("archiveDocumentsFromService: %v", err)
	}
	if !out.Archived {
		t.Error("Archived = false, want true")
	}
	if !reflect.DeepEqual(out.UpdatedIDs, []string{"d1"}) {
		t.Errorf("UpdatedIDs = %v, want [d1]", out.UpdatedIDs)
	}
	if !reflect.DeepEqual(out.AlreadyInState, []string{"d2"}) {
		t.Errorf("AlreadyInState = %v, want [d2]", out.AlreadyInState)
	}
	wantFailed := []archiveDocumentFailure{
		{ID: "d3", Error: "fileee_error"},
		{ID: "d4", Error: "error"},
	}
	if !reflect.DeepEqual(out.Failed, wantFailed) {
		t.Errorf("Failed = %+v, want %+v", out.Failed, wantFailed)
	}
	if strings.Contains(fmt.Sprint(out.Failed), "secret backend message") {
		t.Error("Failed leaked raw backend error message")
	}
	if !reflect.DeepEqual(svc.updatedIDs, []string{"d1"}) {
		t.Errorf("Update called for %v, want only [d1]", svc.updatedIDs)
	}

	// Unarchive d1 (Archived: false)
	_, out2, err := archiveDocumentsFromService(context.Background(), svc, archiveDocumentsInput{
		IDs:      []string{"d1"},
		Archived: &f,
	})
	if err != nil {
		t.Fatalf("unarchive: %v", err)
	}
	if out2.Archived {
		t.Error("out2.Archived = true, want false")
	}
	if !reflect.DeepEqual(out2.UpdatedIDs, []string{"d1"}) {
		t.Errorf("out2.UpdatedIDs = %v, want [d1]", out2.UpdatedIDs)
	}
	if svc.docs["d1"].Attributes.Read == nil || *svc.docs["d1"].Attributes.Read {
		t.Errorf("d1.Read = %v, want false", svc.docs["d1"].Attributes.Read)
	}
}

func TestArchiveDocumentsHandlerValidationBeforeClientFor(t *testing.T) {
	handler := archiveDocumentsHandler(nil, discardLogger())

	if _, _, err := handler(context.Background(), nil, archiveDocumentsInput{}); err == nil {
		t.Fatal("expected error for empty ids")
	}

	tooMany := make([]string, maxArchiveBatch+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("doc-%d", i)
	}
	if _, _, err := handler(context.Background(), nil, archiveDocumentsInput{IDs: tooMany}); err == nil {
		t.Fatal("expected error for > maxArchiveBatch ids")
	}

	for _, bad := range []string{"  ", "abc/def", "../etc", "id?x=1", "id#frag"} {
		if _, _, err := handler(context.Background(), nil, archiveDocumentsInput{IDs: []string{bad}}); err == nil {
			t.Errorf("expected validation error for id %q", bad)
		}
	}

	_, _, err := handler(context.Background(), nil, archiveDocumentsInput{IDs: []string{"valid-doc-1"}})
	if err == nil || !strings.Contains(err.Error(), "no verified identity") {
		t.Errorf("expected clientFor no-verified-identity error, got: %v", err)
	}
}
