package main

import (
	"bytes"
	"encoding/binary"
)

// OLE2 复合文件容器（.xls 外壳），只装一个 Workbook 流。
// 小流（<4096）走 mini 流，大流走普通扇区，DIFAT 链完整实现。

const (
	cfbSectorSize     = 512
	cfbMiniSectorSize = 64
	cfbMiniCutoff     = 4096

	cfbFreeSect = 0xFFFFFFFF
	cfbEndChain = 0xFFFFFFFE
	cfbFatSect  = 0xFFFFFFFD
	cfbDifSect  = 0xFFFFFFFC
	cfbNoStream = 0xFFFFFFFF
)

func writeCFB(workbook []byte) []byte {
	useMini := len(workbook) < cfbMiniCutoff

	// 计算各部分扇区数
	var miniStream []byte
	var miniFAT []uint32
	workbookSectors := 0
	miniStreamSectors := 0
	miniFATSectors := 0
	if useMini {
		miniCount := (len(workbook) + cfbMiniSectorSize - 1) / cfbMiniSectorSize
		miniStream = make([]byte, miniCount*cfbMiniSectorSize)
		copy(miniStream, workbook)
		miniStreamSectors = (len(miniStream) + cfbSectorSize - 1) / cfbSectorSize
		miniFAT = make([]uint32, miniFATSectorsCount(miniCount)*128)
		for i := range miniFAT {
			miniFAT[i] = cfbFreeSect
		}
		for i := 0; i < miniCount; i++ {
			if i == miniCount-1 {
				miniFAT[i] = cfbEndChain
			} else {
				miniFAT[i] = uint32(i + 1)
			}
		}
		miniFATSectors = len(miniFAT) / 128
	} else {
		workbookSectors = (len(workbook) + cfbSectorSize - 1) / cfbSectorSize
	}
	dirSectors := 1 // 2 个目录项装在一个扇区里（每扇区 4 项）

	// 迭代求 FAT / DIFAT 扇区数
	dataSectors := workbookSectors + miniStreamSectors + miniFATSectors + dirSectors
	fatSectors, difatSectors := 0, 0
	for {
		total := dataSectors + fatSectors + difatSectors
		needFat := (total + 127) / 128
		needDifat := 0
		if needFat > 109 {
			needDifat = (needFat - 109 + 126) / 127
		}
		if needFat == fatSectors && needDifat == difatSectors {
			break
		}
		fatSectors, difatSectors = needFat, needDifat
	}
	totalSectors := dataSectors + fatSectors + difatSectors

	// 分配扇区号：先数据，再目录、miniFAT、FAT、DIFAT
	next := 0
	alloc := func(n int) int {
		start := next
		next += n
		return start
	}
	var workbookStart, miniStreamStart, miniFATStart int
	if useMini {
		miniStreamStart = alloc(miniStreamSectors)
		miniFATStart = alloc(miniFATSectors)
	} else {
		workbookStart = alloc(workbookSectors)
	}
	dirStart := alloc(dirSectors)
	fatStart := alloc(fatSectors)
	difatStart := alloc(difatSectors)

	// FAT
	fat := make([]uint32, fatSectors*128)
	for i := range fat {
		fat[i] = cfbFreeSect
	}
	chain := func(start, count int) {
		for i := 0; i < count; i++ {
			if i == count-1 {
				fat[start+i] = cfbEndChain
			} else {
				fat[start+i] = uint32(start + i + 1)
			}
		}
	}
	if useMini {
		chain(miniStreamStart, miniStreamSectors)
		chain(miniFATStart, miniFATSectors)
	} else {
		chain(workbookStart, workbookSectors)
	}
	chain(dirStart, dirSectors)
	for i := 0; i < fatSectors; i++ {
		fat[fatStart+i] = cfbFatSect
	}
	for i := 0; i < difatSectors; i++ {
		fat[difatStart+i] = cfbDifSect
	}

	// 目录
	dir := make([]byte, cfbSectorSize)
	// Root Entry
	rootStart, rootSize := uint32(cfbEndChain), uint64(0)
	if useMini {
		rootStart = uint32(miniStreamStart)
		rootSize = uint64(len(miniStream))
	}
	writeDirEntry(dir[0:128], "Root Entry", 5, cfbNoStream, cfbNoStream, 1, rootStart, rootSize)
	// Workbook
	wbStart := uint32(workbookStart)
	if useMini {
		wbStart = 0 // mini 流内起始 mini 扇区
	}
	writeDirEntry(dir[128:256], "Workbook", 2, cfbNoStream, cfbNoStream, cfbNoStream, wbStart, uint64(len(workbook)))

	// 组装文件
	var buf bytes.Buffer
	buf.Write(cfbHeader(fatSectors, dirStart, miniFATStart, miniFATSectors, difatStart, difatSectors, fatStart, useMini))
	sectors := make([][]byte, totalSectors)
	put := func(start int, data []byte) {
		for i := 0; i*cfbSectorSize < len(data) || (len(data) == 0 && i == 0); i++ {
			sec := make([]byte, cfbSectorSize)
			lo := i * cfbSectorSize
			hi := lo + cfbSectorSize
			if hi > len(data) {
				hi = len(data)
			}
			if lo < len(data) {
				copy(sec, data[lo:hi])
			}
			sectors[start+i] = sec
			if len(data) == 0 {
				break
			}
		}
	}
	if useMini {
		put(miniStreamStart, miniStream)
		mf := make([]byte, len(miniFAT)*4)
		for i, v := range miniFAT {
			binary.LittleEndian.PutUint32(mf[i*4:], v)
		}
		put(miniFATStart, mf)
	} else {
		put(workbookStart, workbook)
	}
	put(dirStart, dir)
	fatBytes := make([]byte, len(fat)*4)
	for i, v := range fat {
		binary.LittleEndian.PutUint32(fatBytes[i*4:], v)
	}
	put(fatStart, fatBytes)
	// DIFAT 扇区：每扇区 127 个 FAT 扇区号 + 下一个 DIFAT 扇区号
	for d := 0; d < difatSectors; d++ {
		sec := make([]byte, cfbSectorSize)
		for i := 0; i < 127; i++ {
			idx := 109 + d*127 + i
			v := uint32(cfbFreeSect)
			if idx < fatSectors {
				v = uint32(fatStart + idx)
			}
			binary.LittleEndian.PutUint32(sec[i*4:], v)
		}
		nextDifat := uint32(cfbEndChain)
		if d+1 < difatSectors {
			nextDifat = uint32(difatStart + d + 1)
		}
		binary.LittleEndian.PutUint32(sec[127*4:], nextDifat)
		sectors[difatStart+d] = sec
	}
	for _, sec := range sectors {
		if sec == nil {
			sec = make([]byte, cfbSectorSize)
		}
		buf.Write(sec)
	}
	return buf.Bytes()
}

func miniFATSectorsCount(miniCount int) int {
	n := (miniCount + 127) / 128
	if n < 1 {
		n = 1
	}
	return n
}

func cfbHeader(fatSectors, dirStart, miniFATStart, miniFATSectors, difatStart, difatSectors, fatStart int, useMini bool) []byte {
	h := make([]byte, cfbSectorSize)
	copy(h, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})
	le := binary.LittleEndian
	le.PutUint16(h[24:], 0x003E) // minor version
	le.PutUint16(h[26:], 0x0003) // major version 3
	le.PutUint16(h[28:], 0xFFFE) // byte order
	le.PutUint16(h[30:], 9)      // sector shift 512
	le.PutUint16(h[32:], 6)      // mini sector shift 64
	le.PutUint32(h[40:], 0)      // directory sectors (v3 为 0)
	le.PutUint32(h[44:], uint32(fatSectors))
	le.PutUint32(h[48:], uint32(dirStart))
	le.PutUint32(h[52:], 0) // transaction
	le.PutUint32(h[56:], cfbMiniCutoff)
	if useMini {
		le.PutUint32(h[60:], uint32(miniFATStart))
		le.PutUint32(h[64:], uint32(miniFATSectors))
	} else {
		le.PutUint32(h[60:], cfbEndChain)
		le.PutUint32(h[64:], 0)
	}
	if difatSectors > 0 {
		le.PutUint32(h[68:], uint32(difatStart))
	} else {
		le.PutUint32(h[68:], cfbEndChain)
	}
	le.PutUint32(h[72:], uint32(difatSectors))
	for i := 0; i < 109; i++ {
		v := uint32(cfbFreeSect)
		if i < fatSectors {
			v = uint32(fatStart + i)
		}
		le.PutUint32(h[76+i*4:], v)
	}
	return h
}

func writeDirEntry(e []byte, name string, typ byte, left, right, child, start uint32, size uint64) {
	// 名字 UTF-16LE + 结尾空字符
	runes := []rune(name)
	for i, r := range runes {
		binary.LittleEndian.PutUint16(e[i*2:], uint16(r))
	}
	binary.LittleEndian.PutUint16(e[64:], uint16((len(runes)+1)*2))
	e[66] = typ
	e[67] = 1 // red-black tree color: black
	binary.LittleEndian.PutUint32(e[68:], left)
	binary.LittleEndian.PutUint32(e[72:], right)
	binary.LittleEndian.PutUint32(e[76:], child)
	binary.LittleEndian.PutUint32(e[116:], start)
	binary.LittleEndian.PutUint64(e[120:], size)
}
