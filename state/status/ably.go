package status

type SyncKind string

const (
	SyncKindUpsert SyncKind = "upsert"
	SyncKindDelete SyncKind = "delete"
)
