package dev.quartz.ide;

import java.awt.Component;
import java.awt.Graphics;
import java.awt.Graphics2D;
import java.awt.Image;
import java.awt.RenderingHints;
import javax.swing.Icon;
import javax.swing.ImageIcon;

final class QuartzIcon implements Icon {
    static final Icon INSTANCE = new QuartzIcon();
    private static final int SIZE = 16;
    private final Image image = new ImageIcon(QuartzIcon.class.getResource("/icons/quartz.png")).getImage();

    private QuartzIcon() {}

    @Override
    public int getIconWidth() {
        return SIZE;
    }

    @Override
    public int getIconHeight() {
        return SIZE;
    }

    @Override
    public void paintIcon(Component component, Graphics graphics, int x, int y) {
        Graphics scaled = graphics.create(x, y, SIZE, SIZE);
        try {
            if (scaled instanceof Graphics2D graphics2D) {
                graphics2D.setRenderingHint(RenderingHints.KEY_INTERPOLATION,
                    RenderingHints.VALUE_INTERPOLATION_BICUBIC);
            }
            scaled.drawImage(image, 0, 0, SIZE, SIZE, component);
        } finally {
            scaled.dispose();
        }
    }
}
