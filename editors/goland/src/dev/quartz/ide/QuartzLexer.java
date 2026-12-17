package dev.quartz.ide;

import com.intellij.lexer.LexerBase;
import com.intellij.psi.TokenType;
import com.intellij.psi.tree.IElementType;

final class QuartzLexer extends LexerBase {
    static final IElementType TABLE = element("TABLE");
    static final IElementType TYPE = element("TYPE");
    static final IElementType FUNCTION = element("FUNCTION");
    static final IElementType PROPERTY = element("PROPERTY");
    static final IElementType KEYWORD_LITERAL = element("KEYWORD_LITERAL");
    static final IElementType NUMBER = element("NUMBER");
    static final IElementType OPERATOR = element("OPERATOR");
    static final IElementType IDENTIFIER = element("IDENTIFIER");
    static final IElementType DIRECTIVE = element("DIRECTIVE");
    static final IElementType STRING = element("STRING");
    static final IElementType LINE_COMMENT = element("LINE_COMMENT");
    static final IElementType BLOCK_COMMENT = element("BLOCK_COMMENT");
    static final IElementType LEFT_BRACE = element("LEFT_BRACE");
    static final IElementType RIGHT_BRACE = element("RIGHT_BRACE");
    static final IElementType LEFT_PAREN = element("LEFT_PAREN");
    static final IElementType RIGHT_PAREN = element("RIGHT_PAREN");
    static final IElementType COLON = element("COLON");
    static final IElementType PUNCTUATION = element("PUNCTUATION");

    private CharSequence buffer = "";
    private int bufferEnd;
    private int tokenStart;
    private int tokenEnd;
    private IElementType token;

    @Override
    public void start(CharSequence buffer, int startOffset, int endOffset, int initialState) {
        this.buffer = buffer;
        bufferEnd = endOffset;
        tokenEnd = startOffset;
        advance();
    }

    @Override
    public void advance() {
        tokenStart = tokenEnd;
        if (tokenStart == bufferEnd) {
            token = null;
            return;
        }
        char first = buffer.charAt(tokenEnd++);
        token = switch (first) {
            case '{' -> LEFT_BRACE;
            case '}' -> RIGHT_BRACE;
            case '(' -> LEFT_PAREN;
            case ')' -> RIGHT_PAREN;
            case ':' -> COLON;
            case '?', '.', ',' -> PUNCTUATION;
            case '"' -> readString();
            case '/' -> readComment();
            case '=' -> consumeIf('=') ? OPERATOR : TokenType.BAD_CHARACTER;
            case '!' -> consumeIf('=') ? OPERATOR : TokenType.BAD_CHARACTER;
            case '<', '>' -> {
                consumeIf('=');
                yield OPERATOR;
            }
            case '&' -> consumeIf('&') ? OPERATOR : TokenType.BAD_CHARACTER;
            case '|' -> consumeIf('|') ? OPERATOR : TokenType.BAD_CHARACTER;
            case '-' -> {
                if (tokenEnd < bufferEnd && isAsciiDigit(buffer.charAt(tokenEnd))) {
                    yield readNumber();
                }
                yield OPERATOR;
            }
            case '@' -> {
                if (tokenEnd < bufferEnd && buffer.charAt(tokenEnd) == '@') {
                    tokenEnd++;
                }
                readIdentifier();
                yield DIRECTIVE;
            }
            default -> {
                if (isAsciiDigit(first)) {
                    yield readNumber();
                }
                yield readWord();
            }
        };
    }

    private boolean consumeIf(char expected) {
        if (tokenEnd < bufferEnd && buffer.charAt(tokenEnd) == expected) {
            tokenEnd++;
            return true;
        }
        return false;
    }

    private static boolean isAsciiDigit(char ch) {
        return ch >= '0' && ch <= '9';
    }

    private IElementType readNumber() {
        while (tokenEnd < bufferEnd && isAsciiDigit(buffer.charAt(tokenEnd))) {
            tokenEnd++;
        }
        if (tokenEnd + 1 < bufferEnd && buffer.charAt(tokenEnd) == '.' && isAsciiDigit(buffer.charAt(tokenEnd + 1))) {
            tokenEnd++;
            while (tokenEnd < bufferEnd && isAsciiDigit(buffer.charAt(tokenEnd))) {
                tokenEnd++;
            }
        }
        if (tokenEnd < bufferEnd && (buffer.charAt(tokenEnd) == 'e' || buffer.charAt(tokenEnd) == 'E')) {
            int exp = tokenEnd + 1;
            if (exp < bufferEnd && (buffer.charAt(exp) == '+' || buffer.charAt(exp) == '-')) {
                exp++;
            }
            if (exp < bufferEnd && isAsciiDigit(buffer.charAt(exp))) {
                tokenEnd = exp + 1;
                while (tokenEnd < bufferEnd && isAsciiDigit(buffer.charAt(tokenEnd))) {
                    tokenEnd++;
                }
            }
        }
        return NUMBER;
    }

    private IElementType readWord() {
        int first = codePointAt(tokenStart);
        if (Character.isWhitespace(first) || (tokenStart == 0 && first == '\ufeff')) {
            while (tokenEnd < bufferEnd && Character.isWhitespace(buffer.charAt(tokenEnd))) {
                tokenEnd++;
            }
            return TokenType.WHITE_SPACE;
        }
        tokenEnd = tokenStart + Character.charCount(first);
        if (first != '_' && !Character.isLetter(first)) {
            return TokenType.BAD_CHARACTER;
        }
        readIdentifier();
        return switch (buffer.subSequence(tokenStart, tokenEnd).toString()) {
            case "table", "enum" -> TABLE;
            case "Int", "BigInt", "String", "Boolean", "Float", "Decimal", "DateTime", "UUID", "Bytes", "Json" -> TYPE;
            case "true", "false", "null", "Cascade", "SetNull", "Restrict", "NoAction" -> KEYWORD_LITERAL;
            case "env", "autoinc", "now", "uuid" -> followedBy('(') ? FUNCTION : IDENTIFIER;
            case "databaseUrl", "schema", "migrations", "output", "seed", "createdAt", "name", "createdBy", "onDelete", "onUpdate" -> followedBy(':') ? PROPERTY : IDENTIFIER;
            default -> IDENTIFIER;
        };
    }

    private boolean followedBy(char expected) {
        int offset = tokenEnd;
        while (offset < bufferEnd && Character.isWhitespace(buffer.charAt(offset))) {
            offset++;
        }
        return offset < bufferEnd && buffer.charAt(offset) == expected;
    }

    private void readIdentifier() {
        while (tokenEnd < bufferEnd) {
            int current = codePointAt(tokenEnd);
            if (current != '_' && !Character.isLetterOrDigit(current)) {
                return;
            }
            tokenEnd += Character.charCount(current);
        }
    }

    private IElementType readString() {
        while (tokenEnd < bufferEnd && !atLineBreak()) {
            char current = buffer.charAt(tokenEnd++);
            if (current == '"') {
                break;
            }
            if (current == '\\' && tokenEnd < bufferEnd && !atLineBreak()) {
                tokenEnd++;
            }
        }
        return STRING;
    }

    private IElementType readComment() {
        if (tokenEnd < bufferEnd && buffer.charAt(tokenEnd) == '/') {
            tokenEnd++;
            while (tokenEnd < bufferEnd && !atLineBreak()) {
                tokenEnd++;
            }
            return LINE_COMMENT;
        }
        if (tokenEnd < bufferEnd && buffer.charAt(tokenEnd) == '*') {
            tokenEnd++;
            while (tokenEnd < bufferEnd) {
                if (buffer.charAt(tokenEnd++) == '*' && tokenEnd < bufferEnd && buffer.charAt(tokenEnd) == '/') {
                    tokenEnd++;
                    break;
                }
            }
            return BLOCK_COMMENT;
        }
        return TokenType.BAD_CHARACTER;
    }

    private boolean atLineBreak() {
        char character = buffer.charAt(tokenEnd);
        return character == '\r' || character == '\n';
    }

    private int codePointAt(int offset) {
        return offset + 1 < bufferEnd ? Character.codePointAt(buffer, offset) : buffer.charAt(offset);
    }

    private static IElementType element(String name) {
        return new IElementType(name, QuartzLanguage.INSTANCE);
    }

    @Override public int getState() { return 0; }
    @Override public IElementType getTokenType() { return token; }
    @Override public int getTokenStart() { return tokenStart; }
    @Override public int getTokenEnd() { return tokenEnd; }
    @Override public CharSequence getBufferSequence() { return buffer; }
    @Override public int getBufferEnd() { return bufferEnd; }
}
