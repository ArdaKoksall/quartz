package dev.quartz.ide;

import com.intellij.openapi.fileTypes.LanguageFileType;
import javax.swing.Icon;

public final class QuartzFileType extends LanguageFileType {
    public static final QuartzFileType INSTANCE = new QuartzFileType();

    private QuartzFileType() {
        super(QuartzLanguage.INSTANCE);
    }

    @Override
    public String getName() {
        return "Quartz";
    }

    @Override
    public String getDescription() {
        return "Quartz file";
    }

    @Override
    public String getDefaultExtension() {
        return "quartz";
    }

    @Override
    public Icon getIcon() {
        return QuartzIcon.INSTANCE;
    }
}
