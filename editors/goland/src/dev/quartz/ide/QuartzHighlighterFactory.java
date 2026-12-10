package dev.quartz.ide;

import com.intellij.lexer.Lexer;
import com.intellij.openapi.editor.DefaultLanguageHighlighterColors;
import com.intellij.openapi.editor.HighlighterColors;
import com.intellij.openapi.editor.colors.TextAttributesKey;
import com.intellij.openapi.fileTypes.SyntaxHighlighter;
import com.intellij.openapi.fileTypes.SyntaxHighlighterBase;
import com.intellij.openapi.fileTypes.SyntaxHighlighterFactory;
import com.intellij.openapi.project.Project;
import com.intellij.openapi.vfs.VirtualFile;
import com.intellij.psi.TokenType;
import com.intellij.psi.tree.IElementType;
import java.util.Map;

public final class QuartzHighlighterFactory extends SyntaxHighlighterFactory {
    @Override
    public SyntaxHighlighter getSyntaxHighlighter(Project project, VirtualFile virtualFile) {
        return new Highlighter();
    }

    private static final class Highlighter extends SyntaxHighlighterBase {
        private static final Map<IElementType, TextAttributesKey> COLORS = Map.ofEntries(
            Map.entry(QuartzLexer.TABLE, DefaultLanguageHighlighterColors.KEYWORD),
            Map.entry(QuartzLexer.TYPE, DefaultLanguageHighlighterColors.PREDEFINED_SYMBOL),
            Map.entry(QuartzLexer.FUNCTION, DefaultLanguageHighlighterColors.FUNCTION_CALL),
            Map.entry(QuartzLexer.PROPERTY, DefaultLanguageHighlighterColors.INSTANCE_FIELD),
            Map.entry(QuartzLexer.KEYWORD_LITERAL, DefaultLanguageHighlighterColors.KEYWORD),
            Map.entry(QuartzLexer.NUMBER, DefaultLanguageHighlighterColors.NUMBER),
            Map.entry(QuartzLexer.OPERATOR, DefaultLanguageHighlighterColors.OPERATION_SIGN),
            Map.entry(QuartzLexer.DIRECTIVE, DefaultLanguageHighlighterColors.METADATA),
            Map.entry(QuartzLexer.STRING, DefaultLanguageHighlighterColors.STRING),
            Map.entry(QuartzLexer.LINE_COMMENT, DefaultLanguageHighlighterColors.LINE_COMMENT),
            Map.entry(QuartzLexer.BLOCK_COMMENT, DefaultLanguageHighlighterColors.BLOCK_COMMENT),
            Map.entry(QuartzLexer.LEFT_BRACE, DefaultLanguageHighlighterColors.BRACES),
            Map.entry(QuartzLexer.RIGHT_BRACE, DefaultLanguageHighlighterColors.BRACES),
            Map.entry(QuartzLexer.LEFT_PAREN, DefaultLanguageHighlighterColors.PARENTHESES),
            Map.entry(QuartzLexer.RIGHT_PAREN, DefaultLanguageHighlighterColors.PARENTHESES),
            Map.entry(QuartzLexer.COLON, DefaultLanguageHighlighterColors.OPERATION_SIGN),
            Map.entry(QuartzLexer.PUNCTUATION, DefaultLanguageHighlighterColors.OPERATION_SIGN),
            Map.entry(TokenType.BAD_CHARACTER, HighlighterColors.BAD_CHARACTER)
        );

        @Override public Lexer getHighlightingLexer() { return new QuartzLexer(); }

        @Override
        public TextAttributesKey[] getTokenHighlights(IElementType tokenType) {
            return pack(COLORS.get(tokenType));
        }
    }
}
