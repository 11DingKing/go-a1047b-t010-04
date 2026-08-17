package domain

import "time"

// DocumentType enumerates the clearance documents required for destination-port
// customs.
type DocumentType string

const (
	DocTypeCustomsDeclaration DocumentType = "customs_declaration"
	DocTypeBillOfLading       DocumentType = "bill_of_lading"
	DocTypeCertificate        DocumentType = "certificate_of_origin"
)

// DocumentStatus tracks whether a document has been filed.
type DocumentStatus string

const (
	DocStatusMissing   DocumentStatus = "missing"
	DocStatusSubmitted DocumentStatus = "submitted"
	DocStatusVerified  DocumentStatus = "verified"
)

// Document is a single clearance artifact associated with a booking.
type Document struct {
	ID          string
	BookingID   string
	Type        DocumentType
	Status      DocumentStatus
	SubmittedAt *time.Time
}

// Submit marks the document as filed at the given time.
func (d *Document) Submit(at time.Time) {
	d.Status = DocStatusSubmitted
	d.SubmittedAt = &at
}

// Verify promotes a submitted document to verified.
func (d *Document) Verify() {
	d.Status = DocStatusVerified
}

// IsSubmitted reports whether the document has been filed (submitted or
// verified).
func (d *Document) IsSubmitted() bool {
	return d.Status == DocStatusSubmitted || d.Status == DocStatusVerified
}

// RequiredDocumentTypes returns the document types every destination-port
// booking must declare before space is locked.
func RequiredDocumentTypes() []DocumentType {
	return []DocumentType{DocTypeCustomsDeclaration, DocTypeBillOfLading}
}

// HasRequiredDocumentTypes checks that the document list covers all required
// types. The documents may still be in "missing" status; this only verifies
// that the requirement has been registered.
func HasRequiredDocumentTypes(docs []Document) bool {
	needed := make(map[DocumentType]bool, len(RequiredDocumentTypes()))
	for _, t := range RequiredDocumentTypes() {
		needed[t] = true
	}
	for _, d := range docs {
		delete(needed, d.Type)
	}
	return len(needed) == 0
}

// AllDocumentsSubmitted reports whether every document in the list has been
// filed (status submitted or verified).
func AllDocumentsSubmitted(docs []Document) bool {
	if len(docs) == 0 {
		return false
	}
	for i := range docs {
		if !docs[i].IsSubmitted() {
			return false
		}
	}
	return true
}
