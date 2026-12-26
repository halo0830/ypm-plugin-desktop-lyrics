from PIL import Image, ImageDraw

S = 256
img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
# vertical gradient lilac -> sky
top = (214, 176, 250); bottom = (120, 180, 255)
for y in range(S):
    t = y / (S - 1)
    c = tuple(int(top[i] * (1 - t) + bottom[i] * t) for i in range(3)) + (255,)
    ImageDraw.Draw(img).line([(0, y), (S, y)], fill=c)
mask = Image.new("L", (S, S), 0)
ImageDraw.Draw(mask).rounded_rectangle([0, 0, S - 1, S - 1], radius=56, fill=255)
img.putalpha(mask)
d = ImageDraw.Draw(img)
# three lyric lines, the middle one highlighted
d.rounded_rectangle([44, 82, 212, 104], radius=11, fill=(255, 255, 255, 110))
d.rounded_rectangle([44, 124, 170, 150], radius=13, fill=(255, 255, 255, 255))
d.rounded_rectangle([44, 170, 196, 192], radius=11, fill=(255, 255, 255, 90))
# small music note accent on the right
d.ellipse([186, 100, 222, 136], fill=(40, 32, 60, 230))
d.rectangle([208, 68, 222, 122], fill=(40, 32, 60, 230))
d.polygon([(208, 68), (238, 80), (238, 96), (208, 84)], fill=(40, 32, 60, 230))
img.save(r"D:/DSH WorkSpace/win fix/ypm-plugin-desktop-lyrics/icon.png")
print("icon ok")
