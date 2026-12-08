const { copyFileSync, mkdirSync } = require('node:fs');
const path = require('node:path');

const extension = path.join(__dirname, '..');
const repo = path.join(extension, '..', '..');
const images = path.join(extension, 'images');
mkdirSync(images, { recursive: true });
copyFileSync(path.join(repo, 'assets', 'quartz-file.png'), path.join(images, 'quartz.png'));
copyFileSync(path.join(repo, 'LICENSE'), path.join(extension, 'LICENSE'));
