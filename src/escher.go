package main

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
)

// Escher 绘图层：把图片库（MSODRAWINGGROUP）和每张表的图片形状
// （MSODRAWING + OBJ）按 BIFF8 规范拼出来。
// 结构对照 LibreOffice 生成的 .xls 逐字节核过。

type blip struct {
	img   *ImageRef
	refs  int
	index int // 1 起
}

func escherRec(ver, inst, typ int, body []byte) []byte {
	out := make([]byte, 8+len(body))
	binary.LittleEndian.PutUint16(out[0:], uint16(inst<<4|ver))
	binary.LittleEndian.PutUint16(out[2:], uint16(typ))
	binary.LittleEndian.PutUint32(out[4:], uint32(len(body)))
	copy(out[8:], body)
	return out
}

func blipType(kind string) (bt byte, sig int, typ int) {
	switch kind {
	case "jpeg":
		return 5, 0x46A, 0xF01D
	case "dib":
		return 7, 0x7A8, 0xF01F
	default: // png
		return 6, 0x6E0, 0xF01E
	}
}

// buildDrawingGroup 生成 MSODRAWINGGROUP 的 Escher 数据。
// drawings: 每张有图的工作表一个，含形状总数（含组形状）。
func buildDrawingGroup(blips []*blip, drawings []drawingInfo) []byte {
	// Dgg
	totalShapes := 0
	maxShapeID := 0
	for _, d := range drawings {
		totalShapes += d.shapeCount
		if d.lastShapeID > maxShapeID {
			maxShapeID = d.lastShapeID
		}
	}
	var dgg bytes.Buffer
	put32 := func(b *bytes.Buffer, v uint32) {
		var tmp [4]byte
		binary.LittleEndian.PutUint32(tmp[:], v)
		b.Write(tmp[:])
	}
	put32(&dgg, uint32(maxShapeID))
	put32(&dgg, uint32(len(drawings)+1)) // cidcl = 簇数+1
	put32(&dgg, uint32(totalShapes))
	put32(&dgg, uint32(len(drawings)))
	for _, d := range drawings {
		put32(&dgg, uint32(d.id))
		put32(&dgg, uint32(d.shapeCount))
	}

	// BstoreContainer：每张图一个 BSE
	var bstore bytes.Buffer
	for _, bl := range blips {
		bstore.Write(buildBSE(bl))
	}

	var body bytes.Buffer
	body.Write(escherRec(0, 0, 0xF006, dgg.Bytes()))
	body.Write(escherRec(15, len(blips), 0xF001, bstore.Bytes()))
	// 绘图默认属性（对照 LibreOffice 原样）
	body.Write(escherRec(3, 3, 0xF00B, []byte{
		0xBF, 0x00, 0x08, 0x00, 0x08, 0x00,
		0x81, 0x01, 0x09, 0x00, 0x00, 0x08,
		0xC0, 0x01, 0x40, 0x00, 0x00, 0x08,
	}))
	// SplitMenuColors
	body.Write(escherRec(0, 4, 0xF11E, []byte{
		0x0D, 0x00, 0x00, 0x08, 0x0C, 0x00, 0x00, 0x08,
		0x17, 0x00, 0x00, 0x08, 0xF7, 0x00, 0x00, 0x10,
	}))
	return escherRec(15, 0, 0xF000, body.Bytes())
}

func buildBSE(bl *blip) []byte {
	bt, sig, typ := blipType(bl.img.Kind)
	uid := md5.Sum(bl.img.Data)

	// BLIP 记录体：uid(16) + tag(1) + 图片数据
	blipBody := make([]byte, 0, 17+len(bl.img.Data))
	blipBody = append(blipBody, uid[:]...)
	blipBody = append(blipBody, 0xFF)
	blipBody = append(blipBody, bl.img.Data...)
	blipRec := escherRec(0, sig, typ, blipBody)

	// BSE 头 36 字节
	hdr := make([]byte, 36)
	hdr[0] = bt
	hdr[1] = bt
	copy(hdr[2:18], uid[:])
	binary.LittleEndian.PutUint16(hdr[18:], 0)                    // tag
	binary.LittleEndian.PutUint32(hdr[20:], uint32(len(blipRec))) // size
	binary.LittleEndian.PutUint32(hdr[24:], uint32(bl.refs))      // cRef
	// foDelay / unused / cbName / unused2 全 0
	body := append(hdr, blipRec...)
	return escherRec(2, int(bt), 0xF007, body)
}

type drawingInfo struct {
	id          int // 绘图编号 1 起
	shapeCount  int // 含组形状
	lastShapeID int
	baseShapeID int // 组形状 ID，图片依次 +1
}

// placedImage 布局后的一张图
type placedImage struct {
	img      *ImageRef
	row, col int
	objID    int
	shapeID  int
}

// buildSheetDrawing 生成一张表的 MSODRAWING 分片（每片后面跟一个 OBJ）。
// 返回分片列表，长度 = 图片数；第一片含容器头，后续片只有单个形状。
func buildSheetDrawing(info drawingInfo, images []placedImage, anchor func(pi placedImage) [9]uint16) [][]byte {
	// 每个图片的 SpContainer
	spContainers := make([][]byte, len(images))
	for i, pi := range images {
		spContainers[i] = buildPictureShape(pi, anchor(pi))
	}
	// 组形状 SpContainer
	groupShape := buildGroupShape(info.baseShapeID)

	// SpgrContainer 体 = 组形状 + 所有图片形状
	spgrBodyLen := len(groupShape)
	for _, sc := range spContainers {
		spgrBodyLen += len(sc)
	}
	// DgContainer 体 = Dg 记录 + SpgrContainer 记录
	dgBody := make([]byte, 8)
	binary.LittleEndian.PutUint32(dgBody[0:], uint32(info.shapeCount))
	binary.LittleEndian.PutUint32(dgBody[4:], uint32(info.lastShapeID))
	dgRec := escherRec(0, info.id, 0xF008, dgBody)

	dgContainerBodyLen := len(dgRec) + 8 + spgrBodyLen

	// 第一片：DgContainer 头 + Dg + SpgrContainer 头 + 组形状 + 第一张图
	var first bytes.Buffer
	writeEscherHeader(&first, 15, 0, 0xF002, dgContainerBodyLen)
	first.Write(dgRec)
	writeEscherHeader(&first, 15, 0, 0xF003, spgrBodyLen)
	first.Write(groupShape)
	first.Write(spContainers[0])

	chunks := [][]byte{first.Bytes()}
	chunks = append(chunks, spContainers[1:]...)
	return chunks
}

func writeEscherHeader(b *bytes.Buffer, ver, inst, typ, length int) {
	var hdr [8]byte
	binary.LittleEndian.PutUint16(hdr[0:], uint16(inst<<4|ver))
	binary.LittleEndian.PutUint16(hdr[2:], uint16(typ))
	binary.LittleEndian.PutUint32(hdr[4:], uint32(length))
	b.Write(hdr[:])
}

func buildGroupShape(shapeID int) []byte {
	// SpGroup (F009)：包围盒 4 个 int32 全 0
	spGroup := escherRec(1, 0, 0xF009, make([]byte, 16))
	// Sp (F00A)：shapeId + flags(0x05 = 组形状)
	spBody := make([]byte, 8)
	binary.LittleEndian.PutUint32(spBody[0:], uint32(shapeID))
	binary.LittleEndian.PutUint32(spBody[4:], 0x05)
	sp := escherRec(2, 0, 0xF00A, spBody)
	return escherRec(15, 0, 0xF004, append(spGroup, sp...))
}

func buildPictureShape(pi placedImage, anchorFields [9]uint16) []byte {
	// Sp (F00A)：inst=75 图片形状
	spBody := make([]byte, 8)
	binary.LittleEndian.PutUint32(spBody[0:], uint32(pi.shapeID))
	binary.LittleEndian.PutUint32(spBody[4:], 0x0A00)
	sp := escherRec(2, 75, 0xF00A, spBody)

	// OPT (F00B)：属性表对照 LibreOffice，改图片编号和名字
	name := "Image " + itoa(pi.objID)
	nameUTF16 := utf16Bytes(name + "\x00")
	type prop struct {
		id  uint16
		val uint32
	}
	props := []prop{
		{0x007F, 0x00800080},
		{0x0085, 2},
		{0x0087, 1},
		{0x4104, uint32(pi.img.blipIdx)}, // 图片库编号（带 blip 标记位）
		{0x0180, 3},
		{0x01BF, 0x00100000},
		{0x01C0, 0x00A46534},
		{0x01C1, 0x00010000},
		{0x01C2, 0x005B9ACB},
		{0x01D6, 2},
		{0x01D7, 2},
		{0x01FF, 0x00090000},
		{0x023F, 0x00020000},
		{0xC380, uint32(len(nameUTF16))}, // 名字（复杂属性）
	}
	var optBody bytes.Buffer
	for _, pr := range props {
		var tmp [6]byte
		binary.LittleEndian.PutUint16(tmp[0:], pr.id)
		binary.LittleEndian.PutUint32(tmp[2:], pr.val)
		optBody.Write(tmp[:])
	}
	optBody.Write(nameUTF16)
	opt := escherRec(3, len(props), 0xF00B, optBody.Bytes())

	// ClientAnchor (F010)：9 个 uint16
	anchorBody := make([]byte, 18)
	for i, v := range anchorFields {
		binary.LittleEndian.PutUint16(anchorBody[i*2:], v)
	}
	anchor := escherRec(0, 0, 0xF010, anchorBody)

	// ClientData (F011)：空
	clientData := escherRec(0, 0, 0xF011, nil)

	var body bytes.Buffer
	body.Write(sp)
	body.Write(opt)
	body.Write(anchor)
	body.Write(clientData)
	return escherRec(15, 0, 0xF004, body.Bytes())
}

// buildOBJ 图片的 OBJ 记录（FtCmo + FtEnd）
func buildOBJ(objID int) []byte {
	out := make([]byte, 26)
	binary.LittleEndian.PutUint16(out[0:], 0x0015) // FtCmo
	binary.LittleEndian.PutUint16(out[2:], 18)
	binary.LittleEndian.PutUint16(out[4:], 8) // ot = picture
	binary.LittleEndian.PutUint16(out[6:], uint16(objID))
	binary.LittleEndian.PutUint16(out[8:], 0x6011) // flags
	// 12 字节保留 + FtEnd(0,0) 全 0
	return out
}

func utf16Bytes(s string) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		if r > 0xFFFF {
			r1, r2 := encodeSurrogate(r)
			out = append(out, byte(r1), byte(r1>>8), byte(r2), byte(r2>>8))
		} else {
			out = append(out, byte(r), byte(r>>8))
		}
	}
	return out
}

func encodeSurrogate(r rune) (uint16, uint16) {
	r -= 0x10000
	return uint16(0xD800 + (r >> 10)), uint16(0xDC00 + (r & 0x3FF))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
