#!/usr/bin/env python3
"""生成 app.ico：蓝底圆角方块 + 白色表格网格。"""
import os
from PIL import Image, ImageDraw

S = 256
img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
d = ImageDraw.Draw(img)
# 蓝色圆角底
d.rounded_rectangle([8, 8, S - 8, S - 8], radius=44, fill=(48, 102, 204, 255))
# 白色表格
x0, y0, x1, y1 = 48, 58, S - 48, S - 58
d.rounded_rectangle([x0, y0, x1, y1], radius=10, fill=(255, 255, 255, 255))
# 表头行
d.rounded_rectangle([x0, y0, x1, y0 + 36], radius=10, fill=(23, 54, 110, 255))
d.rectangle([x0, y0 + 26, x1, y0 + 36], fill=(23, 54, 110, 255))
# 网格线
for i in range(1, 4):
    x = x0 + (x1 - x0) * i // 4
    d.line([x, y0, x, y1], fill=(48, 102, 204, 255), width=5)
for i in range(1, 4):
    y = y0 + 36 + (y1 - y0 - 36) * i // 4
    d.line([x0, y, x1, y], fill=(160, 190, 230, 255), width=5)

img.save(os.path.join(os.path.dirname(os.path.abspath(__file__)), "app.ico"), format="ICO", sizes=[(16, 16), (32, 32), (48, 48), (256, 256)])
print("app.ico written")
