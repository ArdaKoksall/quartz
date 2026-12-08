package dev.quartz.ide;

import com.intellij.lang.Language;

final class QuartzLanguage extends Language {
    static final QuartzLanguage INSTANCE = new QuartzLanguage();

    private QuartzLanguage() {
        super("Quartz");
    }
}
