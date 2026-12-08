package dev.quartz.ide;

import com.intellij.lang.BracePair;
import com.intellij.lang.PairedBraceMatcher;
import com.intellij.psi.PsiFile;
import com.intellij.psi.TokenType;
import com.intellij.psi.tree.IElementType;

public final class QuartzBraceMatcher implements PairedBraceMatcher {
    @Override
    public BracePair[] getPairs() {
        return new BracePair[] {
            new BracePair(QuartzLexer.LEFT_BRACE, QuartzLexer.RIGHT_BRACE, true),
            new BracePair(QuartzLexer.LEFT_PAREN, QuartzLexer.RIGHT_PAREN, false)
        };
    }

    @Override
    public boolean isPairedBracesAllowedBeforeType(IElementType left, IElementType next) {
        return next == null || next == TokenType.WHITE_SPACE
            || next == QuartzLexer.RIGHT_PAREN || next == QuartzLexer.RIGHT_BRACE;
    }

    @Override
    public int getCodeConstructStart(PsiFile file, int openingOffset) {
        return openingOffset;
    }
}
