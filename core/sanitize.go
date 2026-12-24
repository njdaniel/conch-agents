package core

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxReplyBytes is the longest text CleanReply returns. Conch refuses a request
// over 1 MiB, counted as JSON. JSON can turn one byte into six, so this always
// fits, with 64 KiB to spare for the rest of the request.
const MaxReplyBytes = 160 << 10

// CleanReply makes a model's text safe to post. The result:
//   - can't mention anyone: Conch's rule needs a plain "@", so each becomes the
//     fullwidth U+FF20, which looks the same
//   - has no control, bidirectional or invisible characters, except line breaks,
//     tabs and the few that cleanText allows
//   - is valid UTF-8 of at most maxBytes, or MaxReplyBytes if that is less
//
// The cap cuts without a sign, which can change what a sentence means. Set it
// well above the model's output limit, or tell the reader that text was cut.
//
// An empty result means there is nothing to post. A maxBytes of zero or less
// gives one, because a missing limit isn't permission.
func CleanReply(text string, maxBytes int) string {
	text = strings.ReplaceAll(cleanText(text), "@", "\uff20")
	return strings.TrimSpace(cutText(strings.TrimSpace(text), min(maxBytes, MaxReplyBytes)))
}

// cleanText returns valid UTF-8 in which "\n" is the only line break. It drops
// control characters and all that Unicode lists as invisible (default ignorable)
// or as format characters, because a model may read what a person can't see.
//
// What stays: tabs, a few visible Arabic signs that count as format characters,
// and the joiners and emoji selectors that some scripts and emoji need. Those
// last stay only after a non-ASCII character that isn't a space: one selector,
// one joiner, or both in that order. This limits hidden data to about three bits
// beside each such character, so a long text can still carry a hidden message.
// So can blank characters, such as wide spaces, which also stay.
func cleanText(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\ufffd"), "\r\n", "\n")
	prev := '\n' // the last character kept
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
		case strings.ContainsRune("\r\v\f\u0085\u2028\u2029", r):
			r = '\n'
		case isJoiner(r) || isEmojiSelector(r):
			if prev < utf8.RuneSelf || unicode.IsSpace(prev) || prev == brailleBlank || isJoiner(prev) ||
				isEmojiSelector(prev) && isEmojiSelector(r) {
				return -1
			}
		case unicode.Is(unicode.Prepended_Concatenation_Mark, r):
		case unicode.IsControl(r) || unicode.In(r, unicode.Cf,
			unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1
		}
		prev = r
		return r
	}, s)
}

// brailleBlank looks like a space, but Unicode doesn't count it as one.
const brailleBlank = '\u2800'

func isJoiner(r rune) bool        { return r == '\u200c' || r == '\u200d' }
func isEmojiSelector(r rune) bool { return r == '\ufe0e' || r == '\ufe0f' }

// maxCluster limits how far cutText looks back, so that a long pile of accents
// can't make it drop everything.
const maxCluster = 32

// cutText shortens valid UTF-8 to at most n bytes. It never splits a character,
// and avoids parting a letter from its accents or an emoji from its modifiers.
func cutText(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for !utf8.RuneStart(s[n]) {
		n--
	}
	cut := n
	for range maxCluster {
		next, _ := utf8.DecodeRuneInString(s[cut:])
		last, size := utf8.DecodeLastRuneInString(s[:cut])
		if size == 0 {
			break // everything is one cluster
		}
		if !joinsPrevious(next) && last != '\u200d' {
			return s[:cut]
		}
		cut -= size
	}
	return s[:n]
}

func joinsPrevious(r rune) bool {
	return unicode.IsMark(r) || isJoiner(r) ||
		r >= 0x1f3fb && r <= 0x1f3ff // skin tones
}

// The tags that separate untrusted text in a prompt. See Prompt.Build.
const (
	tagMemory       = "memory"
	tagConversation = "conversation"
	tagRequest      = "request"
)

const tagRemoved = "[tag removed]"

// removeTags replaces everything shaped like one of our tags, with or without a
// nonce. The replacement isn't empty, so what is left on either side can't join
// up into a new tag.
//
// It removes too much rather than too little: "a < request" counts as a tag. It
// can't know every disguise. The nonce, which nobody can guess, is what stops
// text from closing its tag; this only keeps a model from being confused.
func removeTags(s string) string {
	var b strings.Builder
	for {
		start, end := findTag(s)
		if start < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:start])
		b.WriteString(tagRemoved)
		s = s[end:]
	}
}

func hasTag(s string) bool {
	start, _ := findTag(s)
	return start >= 0
}

// findTag returns where the first lookalike tag starts and ends, or -1.
func findTag(s string) (start, end int) {
	for i, r := range s {
		if fold(r) != '<' {
			continue
		}
		body := i + utf8.RuneLen(r)
		for _, name := range []string{tagMemory, tagConversation, tagRequest} {
			if n, ok := cutTagName(s[body:], name); ok {
				return i, body + n + tagTail(s[body+n:])
			}
		}
	}
	return -1, -1
}

// cutTagName reports whether s reads as name, and how many bytes that took. It
// ignores case, spaces, invisible characters, accents and slashes in front, and
// accepts letters that look alike. Up to a third of the letters may be
// non-ASCII ones that the table below doesn't know.
func cutTagName(s, name string) (n int, ok bool) {
	skip := func(slashes bool) {
		for n < len(s) {
			r, size := utf8.DecodeRuneInString(s[n:])
			if !ignorable(r) && !(slashes && fold(r) == '/') {
				return
			}
			n += size
		}
	}
	unknown := 0
	for i, want := range []byte(name) {
		skip(i == 0)
		if n == len(s) {
			return 0, false
		}
		r, size := utf8.DecodeRuneInString(s[n:])
		n += size
		switch got := fold(r); {
		case got == want:
		case want == 'm' && got == 'r': // "rn" looks like "m"
			skip(false)
			r, size = utf8.DecodeRuneInString(s[n:])
			if fold(r) != 'n' {
				return 0, false
			}
			n += size
		case r >= utf8.RuneSelf && got != '<' && unknown < len(name)/3:
			unknown++
		default:
			return 0, false
		}
	}
	return n, true
}

// tagTail is the length of what follows a tag's name: its nonce and bracket.
func tagTail(s string) int {
	for i, r := range s {
		c := fold(r)
		if c == '>' {
			return i + utf8.RuneLen(r)
		}
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || r == '_' ||
			unicode.Is(unicode.Pd, r) || ignorable(r) && !unicode.IsSpace(r)) {
			return i
		}
	}
	return len(s)
}

// RemoveNonce takes a prompt's nonce, and any tag around it, out of the answer to
// that prompt. Models sometimes repeat them. Case, the lookalikes that fold
// knows, and anything but letters and digits in between make no difference. At
// the end, where an answer can be cut off, the nonce's first eight digits are
// enough. Text without the nonce isn't changed. If only punctuation would be
// left, nothing is.
func RemoveNonce(text, nonce string) string {
	if !strongNonce(nonce) {
		return text
	}
	nonce = strings.Map(func(r rune) rune { return rune(fold(r)) }, nonce) // "0" looks like "o"
	// What is left on both sides could make up the nonce again.
	for range 8 {
		cut := cutNonce(text, []byte(nonce))
		if cut == text {
			return text
		}
		text = cut
		if !strings.ContainsFunc(text, func(r rune) bool {
			return !ignorable(r) && (unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.In(r, unicode.So, unicode.Sc))
		}) {
			return ""
		}
	}
	return "" // no accident
}

func cutNonce(text string, nonce []byte) string {
	// The letters and digits as they look, and where each one starts and ends.
	var letters []byte
	var starts, ends []int
	for i, r := range text {
		c := fold(r)
		plain := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		// Some invisible characters count as letters.
		if ignorable(r) || !plain && !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			continue
		}
		if !plain {
			c = 0
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		letters, starts, ends = append(letters, c), append(starts, i), append(ends, i+size)
	}
	var b strings.Builder
	done := 0 // how much of text is dealt with
	cut := func(first, last int) {
		b.WriteString(text[done:max(done, tagStart(text, letters, starts, ends, first))])
		done = ends[last]
		for _, closing := range []string{"\">", "'>", ">", "\uff1e"} {
			if strings.HasPrefix(text[done:], closing) {
				done += len(closing)
				break
			}
		}
	}
	from := 0
	for {
		at := bytes.Index(letters[from:], nonce)
		if at < 0 {
			break
		}
		cut(from+at, from+at+len(nonce)-1)
		from += at + len(nonce)
	}
	for n := len(nonce) - 1; n >= 8; n-- {
		if bytes.HasSuffix(letters[from:], nonce[:n]) {
			cut(len(letters)-n, len(letters)-1)
			break
		}
	}
	return b.String() + text[done:]
}

// tagStart returns where the tag starts whose nonce starts at letter i. It knows
// <request-NONCE>, </request-NONCE>, <request nonce="NONCE"> and the like. A
// tag's name without any of its punctuation is just a word, and stays.
func tagStart(text string, letters []byte, starts, ends []int, i int) int {
	const brackets = "</@\uff1c\uff0f\uff20"
	open := func(i int) int { return len(strings.TrimRight(text[:starts[i]], brackets)) }
	for _, name := range []string{"nonce", tagMemory, tagConversation, tagRequest} {
		n := i - len(name)
		if n < 0 || string(letters[n:i]) != name {
			continue
		}
		between := text[ends[i-1]:starts[i]]
		if strings.Trim(between, "-_= '\"\\") == "" && (strings.ContainsAny(between, "-_=") || open(n) < starts[n]) {
			i = n
		}
	}
	return open(i)
}

// ignorable reports whether r is blank, invisible or only an accent.
func ignorable(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.IsMark(r) ||
		unicode.In(r, unicode.Cf, unicode.Zs, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point) ||
		r == '\u2800' || r == utf8.RuneError
}

// fold returns the plain character that r looks like, in lower case, or r.
func fold(r rune) byte {
	switch {
	case r >= 0xff01 && r <= 0xff5e: // fullwidth forms of ASCII
		r -= 0xff01 - '!'
	case r >= 0x1d400 && r <= 0x1d6a3: // mathematical letters, A-Z then a-z
		if r = (r-0x1d400)%52 + 'A'; r > 'Z' {
			r += 'a' - 'Z' - 1
		}
	case r >= 0x1ccd6 && r <= 0x1ccef: // outlined capitals
		r -= 0x1ccd6 - 'A'
	case r >= 0x1ccf0 && r <= 0x1ccf9: // outlined digits
		r -= 0x1ccf0 - '0'
	case r >= 0x1d7ce && r <= 0x1d7ff: // mathematical digits
		r = (r-0x1d7ce)%10 + '0'
	}
	if c, ok := lookalikes[r]; ok {
		return c
	}
	if r >= utf8.RuneSelf {
		return 0
	}
	if r >= 'A' && r <= 'Z' {
		r += 'a' - 'A'
	}
	return byte(r)
}

// lookalikes covers only the characters that our tags use. It was made from
// Unicode's confusables.txt 18.0.0 and the compatibility decompositions in
// UnicodeData.txt 15.0.0 (see THIRD_PARTY_NOTICES.md), plus digits and signs
// that people use as letters, and more kinds of bracket.
var lookalikes = func() map[rune]byte {
	m := map[rune]byte{}
	for c, like := range map[byte]string{
		'/': "\\∖⧵＼﹨᜵⁁⁄∕╱⟋⧶⧸Ⳇⳇ⼃〳ノ㇒㇓㋨丿ﾉ\U0001d23a",
		'<': "〈⟨〈❬❰≺⧼≤⩽˂ᐸᚲ‹≮❮ⵦ﹤\U0001032d\U00016aec\U0001d236",
		'>': "〉⟩〉❭❱≻⧽≥⩾˃ᐳ›≯❯﹥\U00016f3f\U0001d237",
		'a': "4@ªÀÁÂÃÄÅàáâãäåĀāĂăĄąǍǎǞǟǠǡǺǻȀȁȂȃȦȧɑΆΑάαАаӐӑӒӓᎪᗅᴬᵃᵅḀḁẠạẢảẤấẦầẨẩẪẫẬậẮắẰằẲẳẴẵẶặἀἁἂἃἄἅἆἇἈἉἊἋἌἍἎἏὰάᾀᾁᾂᾃᾄᾅᾆᾇᾈᾉᾊᾋᾌᾍᾎᾏᾰᾱᾲᾳᾴᾶᾷᾸᾹᾺΆᾼₐÅ⍶⍺⒜ⒶⓐⱭꓮꭤꭺ\U000102a0\U00016f40\U0001d6a8\U0001d6c2\U0001d6e2\U0001d6fc\U0001d71c\U0001d736\U0001d756\U0001d770\U0001d790\U0001d7aa\U0001e030\U0001e051\U0001f110\U0001f130",
		'c': "¢ÇçĆćĈĉĊċČčȻȼϲϹСсҪҫငၚᏟᲃᴄᶜḈḉ₡ℂℭⅭⅽ⒞ⒸⓒⲤⲥꓚꟲꮯ￠\U000102a2\U00010302\U00010415\U0001043d\U0001051b\U000118e9\U000118f2\U0001d134\U0001e03f\U0001e05e\U0001e06b\U0001f112\U0001f12b\U0001f132\U0001f16e\U0001f74c",
		'e': "3ÈÉÊËèéêëĒēĔĕĖėĘęĚěȄȅȆȇȨȩɆɇΕεϵЀЁЕеѐёҼҽҾҿӖӗᎬᴱᵉḔḕḖḗḘḙḚḛḜḝẸẹẺẻẼẽẾếỀềỂểỄễỆệₑ℮ℯℰⅇ⋿⒠Ⓔⓔⴹꓰꗋꬲꭼ\U00010286\U000118a6\U000118ae\U000118c6\U000118ce\U0001d6ac\U0001d6e6\U0001d720\U0001d75a\U0001d794\U0001e035\U0001e056\U0001f114\U0001f134",
		'i': "1l|!¡¹ÌÍÎÏìíîïĨĩĪīĬĭĮįİıĹĺĻļĽľŁłƖƗƚǀǏǐȈȉȊȋȽɨɩɪɫɭˡΊΐΙΪίιϊІЇіїӀӏՒւ\u05c0\u05d5\u05df\u0622\u0623\u0625\u0627\u0661\u0673۱\u07ca।၊ᎥᏞᒪᛁᛅᛐᴵᴸᵢᵻᵼᶤᶥᶦᶧᶩḬḭḮḯḶḷḸḹḺḻḼḽỈỉỊịἰἱἲἳἴἵἶἷἸἹἺἻἼἽἾἿὶίιῐῑῒΐῖῗῘῙῚΊⁱ₁ₗℐℑℒℓℹⅈⅠⅬⅰⅼ↿∣∤⍳⍸⏽①⑴⒤⒧ⒾⓁⓘⓛ│┃ⱢⲒⲓⳐⳑⵊⵏꓡꓲꕯꙆꙇꞀꞁꞮꟾ꠰꣎꩝ꭞꭵꮮ\ufb35\ufb4b\ufd3c\ufd3d︱\ufe81\ufe82\ufe83\ufe84\ufe87\ufe88\ufe8d\ufe8e￨\U0001028a\U00010309\U00010320\U0001041b\U00010443\U0001050e\U00010526\U000107b6\U00010926\U00010c3e\U00010ca5\U00010ce5\U00010cfa\U00011047\U000110c0\U00011141\U000111c5\U0001144b\U000115c5\U00011641\U000118a3\U000118b2\U000118c3\U000118d2\U00011c41\U00016ae4\U00016f16\U00016f28\U0001d100\U0001d22a\U0001d377\U0001d6a4\U0001d6b0\U0001d6ca\U0001d6ea\U0001d704\U0001d724\U0001d73e\U0001d75e\U0001d778\U0001d798\U0001d7b2\U0001e04c\U0001e050\U0001e068\U0001e141\U0001e8c7\U0001ed01\U0001ee00\U0001ee80\U0001f118\U0001f11b\U0001f138\U0001f13b\U0001fbf1",
		'm': "µΜμϺϻМмӍӎᎷᗰᛖᴹᵐḾḿṀṁṂṃₘℳⅯⅿ⒨ⓂⓜⲘⲙꓟꮇ\U000102b0\U00010311\U00010c21\U0001d6b3\U0001d6ed\U0001d727\U0001d761\U0001d79b\U0001f11c\U0001f13c",
		'n': "ÑñŃńŅņŇňŊŋƝƞǸǹȠɲɳΉΗΝήηνՂՈՌղոռበᑎᴺᵑᵰᶮᶯṄṅṆṇṈṉṊṋἠἡἢἣἤἥἦἧἨἩἪἫἬἭἮἯὴήᾐᾑᾒᾓᾔᾕᾖᾗᾘᾙᾚᾛᾜᾝᾞᾟῂῃῄῆῇῊΉῌⁿₙℕ∩⋂⒩ⓃⓝⲚⲛꓠꓵ\U0001018e\U00010513\U00011abe\U00016ad1\U0001d245\U0001d6ae\U0001d6b4\U0001d6c8\U0001d6e8\U0001d6ee\U0001d702\U0001d722\U0001d728\U0001d73c\U0001d75c\U0001d762\U0001d776\U0001d796\U0001d79c\U0001d7b0\U0001f11d\U0001f13d",
		'o': "0ºÒÓÔÕÖØòóôõöøŌōŎŏŐőƟƠơǑǒǪǫǬǭǾǿȌȍȎȏȪȫȬȭȮȯȰȱɵΌΘΟΣθοςσόϑϚϛϬϭϴОоѲѳӦӧӨөӪӫՕօ\u05e1\u0629\u0647\u0665\u06be\u06c0\u06c1\u06c2\u06c3\u06d5۵\u06ff\u07c0\u07cb\u0840०০੦૦ଠ୦௦౦೦ഠ൦๐໐တဝ၀თჿᄋᆼዐፀᎤᎾᏫ០ᨲᩅ᪀᪐ᲂᲗᲿᴏᴑᴼᵒᶱᶿṌṍṎṏṐṑṒṓỌọỎỏỐốỒồỔổỖỗỘộỚớỜờỞởỠỡỢợὀὁὂὃὄὅὈὉὊὋὌὍὸόῸΌ⁰₀ₒℴ∅⊖⊝⌀⍥⍬⒪Ⓞⓞ⓪ⲊⲋⲐⲑⲞⲟⴱⵁⵔ〇ㅇ㈇㉧ꓳꚢꝊꝋꬽꬾꭴꮎꮻ\ufb41\ufba4\ufba5\ufba6\ufba7\ufba8\ufba9\ufbaa\ufbab\ufbac\ufbad\ufcd9\ufe93\ufe94\ufee9\ufeea\ufeeb\ufeecﾷ\U00010292\U000102ab\U0001030f\U00010404\U0001042c\U000104c2\U000104ea\U00010516\U0001051e\U000107a2\U0001092c\U00010c17\U00010d07\U00011116\U00011124\U000114d0\U000118a8\U000118b5\U000118b7\U000118c8\U000118d5\U000118d7\U000118e0\U0001699b\U00016ae9\U00016e80\U0001d21a\U0001d6af\U0001d6b6\U0001d6b9\U0001d6ba\U0001d6c9\U0001d6d0\U0001d6d3\U0001d6d4\U0001d6dd\U0001d6e9\U0001d6f0\U0001d6f3\U0001d6f4\U0001d703\U0001d70a\U0001d70d\U0001d70e\U0001d717\U0001d723\U0001d72a\U0001d72d\U0001d72e\U0001d73d\U0001d744\U0001d747\U0001d748\U0001d751\U0001d75d\U0001d764\U0001d767\U0001d768\U0001d777\U0001d77e\U0001d781\U0001d782\U0001d78b\U0001d797\U0001d79e\U0001d7a1\U0001d7a2\U0001d7b1\U0001d7b8\U0001d7bb\U0001d7bc\U0001d7c5\U0001e03c\U0001e04e\U0001e05c\U0001e140\U0001e2f0\U0001ee24\U0001ee64\U0001ee84\U0001f11e\U0001f13e\U0001f714\U0001fbf0",
		'q': "ʠԚԛԳԶգզℚ⒬Ⓠⓠⵕꟴ\U000107a5\U0001f120\U0001f140",
		'r': "ŔŕŖŗŘřƦȐȑȒȓɌɍɼɽʀʳЃГгѓҒғᎡᎱᏒᖇᴦᴿᵣᵲṘṙṚṛṜṝṞṟℛℜℝ⒭ⓇⓡⱤⲄⲅꓣꭇꭈꭱꮁꮢ\U000104b4\U000104dc\U000107a8\U00016a19\U00016f35\U0001d216\U0001e033\U0001e054\U0001f121\U0001f12c\U0001f141",
		's': "5$ŚśŜŝŞşŠšſƼƽȘșʂˢЅѕՏտടႽჽᏕᏚᲽᵴᶳṠṡṢṣṤṥṦṧṨṩẛₛ⒮ⓈⓢⴝꓢꕶꜱꟅꮥꮪ\U00010296\U00010420\U00010448\U000118a1\U000118c1\U00016ad6\U00016f3a\U0001e069\U0001f122\U0001f12a\U0001f142",
		't': "7ŢţŤťŦŧƫƬƭƮȚțȾʈΤτТтҬҭ\u07e0ᎢᎿᲄᲅᵀᵗᵵᶵṪṫṬṭṮṯṰṱẗₜ₮⊤⍡⒯Ⓣⓣ⟙ⱦⲦⲧㄒ丅ꓔꔋꚌꚍꭲꮏ\U00010297\U000102b1\U00010315\U000118bc\U000118dc\U00016f0a\U0001d373\U0001d6bb\U0001d6f5\U0001d72f\U0001d769\U0001d7a3\U0001f123\U0001f143\U0001f768",
		'u': "ÙÚÛÜùúûüŨũŪūŬŭŮůŰűŲųƯưƲǓǔǕǖǗǘǙǚǛǜȔȕȖȗɄʉʋΎΥΫΰυϋύϒϓϔЏџՍսሀᏌᑌᴜᵁᵘᵤᵾᶸᶹṲṳṴṵṶṷṸṹṺṻỤụỦủỨứỪừỬửỮữỰựὐὑὒὓὔὕὖὗὙὛὝὟὺύῠῡῢΰῦῧῨῩῪΎ∪⋃⒰ⓊⓤꓴꞞꞟꭎꭒꭟꮜ\U000104ce\U000104f6\U000118b8\U000118d8\U00016f42\U0001d6bc\U0001d6d6\U0001d6f6\U0001d710\U0001d730\U0001d74a\U0001d76a\U0001d784\U0001d7a4\U0001d7be\U0001e06a\U0001f124\U0001f144",
		'v': "ѴѵѶѷ\u05d8\u0667۷ᏙᐯᴠᵛᵥṼṽṾṿⅤⅴ∨⋁⒱Ⓥⓥⱽⴸꓦꛟꮩ\ufb38\U00010197\U0001051d\U00010c1f\U00011706\U000118a0\U000118c0\U00016f08\U0001d20d\U0001d6ce\U0001d708\U0001d742\U0001d77c\U0001d7b6\U0001e145\U0001f125\U0001f145\U0001f708",
		'y': "¥ÝýÿŶŷŸƔƳƴȲȳɎɏɣʏʸˠΓγЎУуўҮүҰұӮӯӰӱӲӳ\u07ccყᎩᎽᒥᲧᵞᵧᶌẎẏẙỲỳỴỵỶỷỸỹỾỿℽℾ⒴ⓎⓨⲨⲩㄚ丫ꓬꚲꭚꭹꮍ￥\U000102b2\U0001050f\U000107b2\U00010c20\U000118a4\U000118c4\U00016f07\U00016f43\U0001d6aa\U0001d6c4\U0001d6e4\U0001d6fe\U0001d71e\U0001d738\U0001d758\U0001d772\U0001d792\U0001d7ac\U0001e041\U0001e04f\U0001e05f\U0001e06d\U0001f128\U0001f148",
	} {
		for _, r := range like {
			m[r] = c
		}
	}
	return m
}()
