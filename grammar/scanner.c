#include "tree_sitter/parser.h"
#include "tree_sitter/alloc.h"
#include <string.h>

enum Token {
    INDENT, DEDENT, END_OF_FILE, BLANK, BAD_INDENT,
    TAG, KEY, COMMENTED_ATTRIBUTE, COMMENT, TEXT, ESCAPE, OPEN, CODE, CLOSE, UNCLOSED,
    INVALID_ATTRIBUTE, INVALID_FENCE
};

typedef enum { BODY, AFTER_TAG, ATTRIBUTES, FENCED } Mode;

// Every nesting step is exactly four spaces. No indentation stack is needed.
typedef struct {
    uint32_t depth;
    Mode mode;
} Scanner;

void *tree_sitter_writerly_external_scanner_create(void) {
    return ts_calloc(1, sizeof(Scanner));
}

void tree_sitter_writerly_external_scanner_destroy(void *payload) {
    ts_free(payload);
}

unsigned tree_sitter_writerly_external_scanner_serialize(void *payload, char *buf) {
    Scanner *s = payload;
    memcpy(buf, &s->depth, sizeof(s->depth));
    buf[sizeof(s->depth)] = (char)s->mode;
    return sizeof(s->depth) + 1;
}

void tree_sitter_writerly_external_scanner_deserialize(void *payload, const char *buf, unsigned n) {
    Scanner *s = payload;
    *s = (Scanner){0};
    if (n == sizeof(s->depth) + 1) {
        memcpy(&s->depth, buf, sizeof(s->depth));
        s->mode = (Mode)buf[sizeof(s->depth)];
    }
}

static void advance(TSLexer *l) { l->advance(l, false); }

static bool take(TSLexer *l, int32_t c) {
    if (l->lookahead != c) return false;
    advance(l);
    return true;
}

static bool newline(TSLexer *l) {
    return l->lookahead == '\n' || l->lookahead == '\r';
}

static void finish_line(TSLexer *l) {
    while (!l->eof(l) && !newline(l)) advance(l);
    take(l, '\r');
    take(l, '\n');
    l->mark_end(l);
}

static bool key_start(int32_t c) {
    return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_';
}

static bool key_char(int32_t c) {
    return key_start(c) || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == ':';
}

static bool emit(Scanner *s, TSLexer *l, enum Token token, Mode mode) {
    l->result_symbol = token;
    s->mode = mode;
    return true;
}

static bool fence(TSLexer *l) {
    return take(l, '`') && take(l, '`') && take(l, '`');
}

// Match the reference parser's Unicode whitespace class within a line.
// CR and LF terminate the line and cannot be escaped this way.
static bool whitespace(int32_t c) {
    return c == ' ' || c == '\t' || c == '\v' || c == '\f' ||
           c == 0x85 || c == 0xa0 || c == 0x1680 ||
           (c >= 0x2000 && c <= 0x200a) || c == 0x2028 || c == 0x2029 ||
           c == 0x202f || c == 0x205f || c == 0x3000;
}

static bool escaped_prefix(TSLexer *l) {
    if (take(l, '|')) return take(l, '>');
    if (take(l, '!')) return take(l, '!');
    if (l->lookahead == '`') return fence(l);
    return whitespace(l->lookahead);
}

static bool excessive_padding(TSLexer *l, bool tabs) {
    unsigned count = 0;
    while (take(l, ' ') || (tabs && take(l, '\t'))) count++;
    return count > 100;
}

// Look ahead without changing the opening marker's range. A later non-space
// makes leading padding significant because fence info is right-trimmed.
static bool invalid_info(TSLexer *l) {
    bool pending = l->lookahead == ' ';
    bool key = false;
    while (!l->eof(l) && !newline(l)) {
        if (pending && !whitespace(l->lookahead)) return true;
        if (take(l, '\\')) {
            if (!l->eof(l) && !newline(l)) advance(l);
        } else if (take(l, '&')) {
            key = true;
        } else if (key && take(l, '=')) {
            key = false;
            pending = excessive_padding(l, true);
        } else {
            advance(l);
        }
    }
    return false;
}

bool tree_sitter_writerly_external_scanner_scan(void *payload, TSLexer *l, const bool *valid) {
    Scanner *s = payload;
    if (l->eof(l) && valid[END_OF_FILE] && !valid[TEXT])
        return emit(s, l, END_OF_FILE, s->mode);
    if (!valid[TEXT] && !valid[CODE]) return false;

    uint32_t base = s->depth * 4;
    l->mark_end(l);
    uint32_t spaces = 0;
    while (l->lookahead == ' ') {
        l->advance(l, s->mode != FENCED || spaces < base);
        spaces++;
    }
    if (s->mode == FENCED && valid[CODE]) {
        if ((l->eof(l) && !spaces) ||
            (spaces < base && !newline(l) && !l->eof(l))) {
            if (!valid[UNCLOSED]) return false;
            return emit(s, l, UNCLOSED, BODY);
        }
        if (spaces == base && fence(l)) {
            l->mark_end(l);
            return emit(s, l, CLOSE, BODY);
        }
        finish_line(l);
        return emit(s, l, CODE, FENCED);
    }

    // Blank lines belong to the common parent of their neighbours. Look
    // ahead for indentation, but commit only the first blank line.
    bool blank = newline(l) || (spaces && l->eof(l));
    uint32_t next = spaces;
    if (blank && (base || s->mode == AFTER_TAG)) {
        take(l, '\r');
        take(l, '\n');
        do {
            next = 0;
            while (take(l, ' ')) next++;
            if (!newline(l)) break;
            take(l, '\r');
            take(l, '\n');
        } while (!l->eof(l));
    }
    if (l->eof(l)) next = 0;
    if (next < base && valid[DEDENT]) {
        s->depth--;
        return emit(s, l, DEDENT, BODY);
    }
    if (next == base + 4 && s->mode == AFTER_TAG && valid[INDENT]) {
        s->depth++;
        return emit(s, l, INDENT, blank ? BODY : ATTRIBUTES);
    }
    // Keep the mark at line start. The grammar consumes the spaces and EOL.
    if (blank) return emit(s, l, BLANK, BODY);
    if (l->eof(l)) return false;
    if (spaces != base || l->lookahead == '\t') {
        finish_line(l);
        return emit(s, l, BAD_INDENT, BODY);
    }
    int32_t first = l->lookahead;
    // Only the first backslash is syntax. Look past any further
    // backslashes to check the prefix, leaving them in the literal text.
    if (valid[ESCAPE] && take(l, '\\')) {
        l->mark_end(l);
        while (take(l, '\\')) {}
        if (escaped_prefix(l)) {
            return emit(s, l, ESCAPE, BODY);
        }
        finish_line(l);
        return emit(s, l, TEXT, BODY);
    }
    if (take(l, '|') && take(l, '>')) {
        l->mark_end(l);
        return emit(s, l, TAG, AFTER_TAG);
    } else if (first == '!' && take(l, '!') && take(l, '!')) {
        if (s->mode == ATTRIBUTES && valid[COMMENTED_ATTRIBUTE]) {
            bool invalid = excessive_padding(l, false);
            finish_line(l);
            return emit(s, l, invalid ? INVALID_ATTRIBUTE : COMMENTED_ATTRIBUTE, ATTRIBUTES);
        }
        finish_line(l);
        return emit(s, l, COMMENT, BODY);
    } else if (first == '`' && fence(l)) {
        l->mark_end(l);
        if (valid[INVALID_FENCE] && invalid_info(l)) {
            finish_line(l);
            return emit(s, l, INVALID_FENCE, FENCED);
        }
        return emit(s, l, OPEN, FENCED);
    }
    if (s->mode == ATTRIBUTES && valid[KEY] && key_start(first)) {
        while (key_char(l->lookahead)) advance(l);
        if (l->lookahead == '=') {
            l->mark_end(l);
            advance(l);
            if (valid[INVALID_ATTRIBUTE] && excessive_padding(l, true)) {
                finish_line(l);
                return emit(s, l, INVALID_ATTRIBUTE, ATTRIBUTES);
            }
            return emit(s, l, KEY, ATTRIBUTES);
        }
    }
    finish_line(l);
    return emit(s, l, TEXT, BODY);
}
