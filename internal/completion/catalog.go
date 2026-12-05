package completion

import (
	"embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Snippet describes a built-in template and its LSP snippet body.
type Snippet struct {
	Prefix      string `json:"prefix"`
	Label       string `json:"label"`
	Body        string `json:"body"`
	Description string `json:"description"`
}

var languages = []string{
	"go", "typescript", "javascript", "typescriptreact", "javascriptreact",
	"python", "rust", "c", "cpp", "json", "yaml", "markdown", "html", "css", "shell",
}

// Languages returns the language IDs known to the built-in completion catalog.
func Languages() []string {
	return slices.Clone(languages)
}

// Keywords returns the keywords and common built-in names for lang.
func Keywords(lang string) []string {
	return slices.Clone(keywordsByLanguage[baseLanguage(lang)])
}

// IsKeyword reports whether word is an exact entry in lang's keyword catalog.
func IsKeyword(lang, word string) bool {
	return slices.Contains(keywordsByLanguage[baseLanguage(lang)], word)
}

// Snippets returns the built-in templates for lang.
func Snippets(lang string) []Snippet {
	return slices.Clone(snippetsByLanguage[baseLanguage(lang)])
}

// KeywordItems returns matching keyword completions for lang.
func KeywordItems(lang, prefix string) []Item {
	var items []Item
	for _, keyword := range keywordsByLanguage[baseLanguage(lang)] {
		if MatchQuality(keyword, prefix) == 0 {
			continue
		}
		items = append(items, Item{
			Label:  keyword,
			Kind:   KindKeyword,
			Insert: keyword,
			Source: FromKeyword,
		})
	}
	return items
}

// SnippetItems returns matching snippet completions for lang.
func SnippetItems(lang, prefix string) []Item {
	var items []Item
	for _, snippet := range snippetsByLanguage[baseLanguage(lang)] {
		// Labels begin with their trigger so Merge can use the same match.
		if MatchQuality(snippet.Label, prefix) == 0 {
			continue
		}
		items = append(items, Item{
			Label:         snippet.Label,
			Detail:        snippet.Prefix,
			Documentation: snippet.Description,
			Kind:          KindSnippet,
			Insert:        snippet.Body,
			Snippet:       true,
			Source:        FromSnippet,
		})
	}
	return items
}

func baseLanguage(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "typescriptreact":
		return "typescript"
	case "javascriptreact":
		return "javascript"
	case "shellscript", "bash", "sh", "zsh":
		return "shell"
	default:
		return lang
	}
}

//go:embed snippets/*.json
var snippetFiles embed.FS

var snippetsByLanguage = loadSnippets()

func loadSnippets() map[string][]Snippet {
	entries, err := snippetFiles.ReadDir("snippets")
	if err != nil {
		panic(err)
	}
	catalog := make(map[string][]Snippet, len(entries))
	for _, entry := range entries {
		data, err := snippetFiles.ReadFile("snippets/" + entry.Name())
		if err != nil {
			panic(err)
		}
		var snippets []Snippet
		if err := json.Unmarshal(data, &snippets); err != nil {
			panic(fmt.Errorf("decode snippets %s: %w", entry.Name(), err))
		}
		for _, snippet := range snippets {
			if err := validateSnippet(snippet.Body); err != nil {
				panic(fmt.Errorf("%s snippet %q: %w", entry.Name(), snippet.Prefix, err))
			}
		}
		lang := strings.TrimSuffix(entry.Name(), ".json")
		catalog[lang] = snippets
	}
	catalog["cpp"] = slices.Concat(catalog["cpp"], catalog["c"])
	return catalog
}

// ECMAScript 2026 lexical keywords, using declarations and common runtime globals.
const ecmaWords = `
	await break case catch class const continue debugger default delete do else enum
	export extends false finally for function if import in instanceof let new null return
	static super switch this throw true try typeof var void while with yield
	implements interface package private protected public
	as async from get meta of set target using

	arguments eval globalThis Infinity NaN undefined isFinite isNaN parseFloat parseInt
	decodeURI decodeURIComponent encodeURI encodeURIComponent
	AggregateError Array ArrayBuffer Atomics BigInt BigInt64Array BigUint64Array Boolean
	DataView Date Error EvalError FinalizationRegistry Float16Array Float32Array Float64Array
	Int8Array Int16Array Int32Array Iterator JSON Map Math Number Object Promise Proxy
	RangeError ReferenceError Reflect RegExp Set SharedArrayBuffer String Symbol SyntaxError
	TypeError Uint8Array Uint8ClampedArray Uint16Array Uint32Array URIError WeakMap WeakRef WeakSet
	console document fetch process queueMicrotask setInterval setTimeout clearInterval clearTimeout window
`

// Additional keywords recognized by the TypeScript 7.0 scanner and common utility types.
const typeScriptWords = `
	abstract accessor any assert asserts bigint boolean constructor declare defer global
	immediate infer intrinsic is keyof module namespace never number object out override
	readonly require satisfies string symbol type unique unknown

	Awaited Capitalize ConstructorParameters Exclude Extract InstanceType Lowercase NoInfer
	NonNullable Omit OmitThisParameter Parameters Partial Pick Readonly Record Required ReturnType
	ThisParameterType ThisType Uncapitalize Uppercase
`

var keywordsByLanguage = map[string][]string{
	// Go language specification, including universe-block identifiers.
	"go": strings.Fields(`
		break case chan const continue default defer else fallthrough for func go goto
		if import interface map package range return select struct switch type var
		any bool byte comparable complex64 complex128 error float32 float64
		int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr
		true false iota nil
		append cap clear close complex copy delete imag len make max min new panic print println real recover
	`),
	"typescript": strings.Fields(ecmaWords + typeScriptWords),
	"javascript": strings.Fields(ecmaWords),
	// Python 3.15 lexical keywords, soft keywords, built-in functions and common exceptions.
	"python": strings.Fields(`
		False None True and as assert async await break class continue def del elif else except
		finally for from global if import in is lambda nonlocal not or pass raise return try while with yield
		_ case lazy match type
		abs aiter all anext any ascii bin bool breakpoint bytearray bytes callable chr classmethod
		compile complex delattr dict dir divmod enumerate eval exec filter float format frozendict
		frozenset getattr globals hasattr hash help hex id input int isinstance issubclass iter
		len list locals map max memoryview min next object oct open ord pow print property range
		repr reversed round sentinel set setattr slice sorted staticmethod str sum super tuple vars zip
		__import__ __name__ NotImplemented Ellipsis BaseException Exception AssertionError
		IndexError KeyError OSError RuntimeError StopIteration TypeError ValueError ZeroDivisionError
	`),
	// Rust 2024 strict, reserved and weak keywords, primitive types and common prelude names.
	"rust": strings.Fields(`
		_ as async await break const continue crate dyn else enum extern false fn for if impl
		in let loop match mod move mut pub ref return self Self static struct super trait true type unsafe use where while
		abstract become box do final gen macro override priv try typeof unsized virtual yield
		'static macro_rules raw safe union
		bool char f32 f64 i8 i16 i32 i64 i128 isize str u8 u16 u32 u64 u128 usize
		Box Clone Copy Default Drop Eq Fn FnMut FnOnce From Into Iterator IntoIterator
		Option None Some Ord PartialEq PartialOrd Result Err Ok Send Sized String Sync
		ToOwned ToString TryFrom TryInto Unpin Vec
		assert assert_eq assert_ne cfg dbg eprintln format matches panic print println todo unreachable vec
	`),
	// C23 keywords, older alternate spellings, preprocessing directives and common standard names.
	"c": strings.Fields(`
		alignas alignof auto bool break case char const constexpr continue default do double else
		enum extern false float for goto if inline int long nullptr register restrict return
		short signed sizeof static static_assert struct switch thread_local true typedef typeof
		typeof_unqual union unsigned void volatile while
		_Alignas _Alignof _Atomic _BitInt _Bool _Complex _Decimal32 _Decimal64 _Decimal128
		_Generic _Imaginary _Noreturn _Static_assert _Thread_local
		include embed define undef defined elif elifdef elifndef endif ifdef ifndef error warning pragma line
		__FILE__ __LINE__ __STDC__ __STDC_VERSION__ __func__ NULL EOF EXIT_SUCCESS EXIT_FAILURE
		int8_t int16_t int32_t int64_t uint8_t uint16_t uint32_t uint64_t ptrdiff_t size_t
		assert calloc errno exit fclose fopen fprintf free fwrite malloc memcmp memcpy memmove
		memset perror printf puts realloc scanf snprintf strlen strcmp strstr va_arg va_end va_list va_start
	`),
	// C++23 keywords, alternative operator spellings, contextual identifiers and common standard names.
	"cpp": strings.Fields(`
		alignas alignof asm auto bool break case catch char char8_t char16_t char32_t class concept
		const consteval constexpr constinit const_cast continue co_await co_return co_yield decltype
		default delete do double dynamic_cast else enum explicit export extern false float for friend
		goto if inline int long mutable namespace new noexcept nullptr operator private protected
		public register reinterpret_cast requires return short signed sizeof static static_assert
		static_cast struct switch template this thread_local throw true try typedef typeid
		typename union unsigned using virtual void volatile wchar_t while
		and and_eq bitand bitor compl not not_eq or or_eq xor xor_eq
		final import module override
		include define undef defined elif elifdef elifndef endif ifdef ifndef error warning pragma line
		__cplusplus __FILE__ __LINE__ __func__ NULL EOF EXIT_SUCCESS EXIT_FAILURE
		int8_t int16_t int32_t int64_t uint8_t uint16_t uint32_t uint64_t ptrdiff_t size_t
		std array begin cerr cin cout end endl exception find forward function make_shared make_unique
		map move optional pair ranges runtime_error shared_ptr sort span string string_view swap
		tuple unique_ptr unordered_map unordered_set variant vector
	`),
	"json": strings.Fields("true false null"),
	"yaml": strings.Fields("true True TRUE false False FALSE null Null NULL ~ .nan .NaN .NAN .inf .Inf .INF"),
	"markdown": {
		"#", "##", "###", "####", "#####", "######", ">", "-", "*", "**", "_", "__", "---",
		"[]()", "![]()", "`", "```", "~~~", "<!--",
	},
	"html": strings.Fields(`
		a article aside audio body button canvas code datalist dd details dialog div dl dt em
		fieldset figcaption figure footer form h1 h2 h3 h4 h5 h6 head header hr html img input
		label legend li link main meta nav ol optgroup option p picture pre script section select
		small source span strong style summary table tbody td template textarea tfoot th thead
		time title tr ul video
	`),
	"css": strings.Fields(`
		@charset @container @font-face @import @keyframes @layer @media @supports
		align-items animation background border border-radius box-shadow box-sizing color content
		display flex flex-direction flex-wrap font-family font-size font-weight gap grid grid-template-columns
		height justify-content line-height margin max-width min-height opacity overflow padding
		position text-align text-decoration transform transition width z-index
		auto block flex-start inherit initial inline inline-block none relative revert unset
	`),
	"shell": strings.Fields(`
		! case coproc do done elif else esac fi for function if in select then time until while
		[[ ]] { } alias bg bind break builtin cd command compgen complete continue declare dirs
		disown echo enable eval exec exit export false fc fg getopts hash help history jobs kill let
		local mapfile popd printf pushd pwd read readonly return set shift shopt source test trap true
		type typeset ulimit umask unalias unset wait
	`),
}
