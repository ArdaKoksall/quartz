package dev.quartz.ide;

import com.intellij.extapi.psi.ASTWrapperPsiElement;
import com.intellij.extapi.psi.PsiFileBase;
import com.intellij.lang.ASTNode;
import com.intellij.lang.ParserDefinition;
import com.intellij.lang.PsiParser;
import com.intellij.lexer.Lexer;
import com.intellij.openapi.fileTypes.FileType;
import com.intellij.openapi.project.Project;
import com.intellij.psi.FileViewProvider;
import com.intellij.psi.PsiElement;
import com.intellij.psi.PsiFile;
import com.intellij.psi.tree.IFileElementType;
import com.intellij.psi.tree.TokenSet;

public final class QuartzParserDefinition implements ParserDefinition {
    private static final IFileElementType FILE = new IFileElementType(QuartzLanguage.INSTANCE);
    private static final TokenSet COMMENTS = TokenSet.create(QuartzLexer.LINE_COMMENT, QuartzLexer.BLOCK_COMMENT);
    private static final TokenSet STRINGS = TokenSet.create(QuartzLexer.STRING);

    @Override
    public Lexer createLexer(Project project) {
        return new QuartzLexer();
    }

    @Override
    public PsiParser createParser(Project project) {
        return (root, builder) -> {
            var file = builder.mark();
            while (!builder.eof()) {
                builder.advanceLexer();
            }
            file.done(root);
            return builder.getTreeBuilt();
        };
    }

    @Override public IFileElementType getFileNodeType() { return FILE; }
    @Override public TokenSet getCommentTokens() { return COMMENTS; }
    @Override public TokenSet getStringLiteralElements() { return STRINGS; }
    @Override public PsiElement createElement(ASTNode node) { return new ASTWrapperPsiElement(node); }

    @Override
    public PsiFile createFile(FileViewProvider provider) {
        return new PsiFileBase(provider, QuartzLanguage.INSTANCE) {
            @Override
            public FileType getFileType() {
                return QuartzFileType.INSTANCE;
            }
        };
    }
}
