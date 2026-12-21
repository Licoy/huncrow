package completion

// Kind uses the numeric values of LSP CompletionItemKind.
type Kind int

const (
	KindText Kind = iota + 1
	KindMethod
	KindFunction
	KindConstructor
	KindField
	KindVariable
	KindClass
	KindInterface
	KindModule
	KindProperty
	KindUnit
	KindValue
	KindEnum
	KindKeyword
	KindSnippet
	KindColor
	KindFile
	KindReference
	KindFolder
	KindEnumMember
	KindConstant
	KindStruct
	KindEvent
	KindOperator
	KindTypeParameter
)

// Source identifies the provider of a completion item.
type Source int

const (
	FromLSP Source = iota + 1
	FromKeyword
	FromSnippet
	FromWord
	FromUserSnippet
)

// Item describes a completion suggestion and the text to insert.
type Item struct {
	Label         string
	Detail        string
	Documentation string
	Kind          Kind
	// Insert uses LSP snippet syntax when Snippet is true.
	Insert  string
	Snippet bool
	Source  Source
	// SortText orders LSP items within a matching tier and defaults to Label.
	SortText string
	// FilterText is matched instead of Label when set by a language server.
	FilterText string
	// LSPIndex locates the original item after filtering and ranking.
	LSPIndex int
	// EditKey distinguishes same-label suggestions with different imports.
	EditKey string
}
