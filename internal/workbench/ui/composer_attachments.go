package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

func formatAttachmentSize(size int64) string {
	if size <= 0 {
		return "0 B"
	}
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	if size < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(size)/1024.0)
	}
	return fmt.Sprintf("%.1f MB", float64(size)/(1024.0*1024.0))
}

func (c *StudioController) browseComposerAttachments() {
	if c.state.Composer.PickingFiles {
		return
	}
	c.state.Composer.PickingFiles = true
	existing := c.existingAttachmentPaths()
	curCount := len(c.state.Composer.Attachments)
	picker := c.hooks.PickFiles
	if picker == nil {
		picker = func(title string) ([]string, error) {
			return vapp.OpenFiles(vapp.OpenFileOptions{
				Title:         title,
				AllowMultiple: true,
			})
		}
	}

	go func() {
		paths, err := picker("选择要上传的文件或图片")
		if err != nil {
			c.postUI(func() {
				c.state.Composer.PickingFiles = false
				if errors.Is(err, vapp.ErrCanceled) {
					return
				}
				c.state.ToastText = "打开文件选择框失败：" + err.Error()
				c.state.ToastOK = false
			})
			return
		}
		added, skippedDir, lastErr := inspectAttachmentPaths(paths, existing, curCount, false)
		c.postUI(func() {
			c.state.Composer.PickingFiles = false
			c.appendComposerAttachments(added, skippedDir, lastErr)
		})
	}()
}

func (c *StudioController) removeComposerAttachment(path string) {
	if len(c.state.Composer.Attachments) == 0 {
		return
	}
	out := c.state.Composer.Attachments[:0]
	for _, att := range c.state.Composer.Attachments {
		if att.Path == path {
			continue
		}
		out = append(out, att)
	}
	c.state.Composer.Attachments = out
}

func (c *StudioController) existingAttachmentPaths() map[string]struct{} {
	existing := make(map[string]struct{}, len(c.state.Composer.Attachments))
	for _, att := range c.state.Composer.Attachments {
		existing[filepath.Clean(att.Path)] = struct{}{}
	}
	return existing
}

func inspectAttachmentPaths(paths []string, existing map[string]struct{}, currentCount int, skipDirs bool) (added []harness.Attachment, skippedDir bool, lastErr string) {
	if len(paths) == 0 {
		return nil, false, ""
	}
	seen := make(map[string]struct{}, len(existing)+len(paths))
	for k := range existing {
		seen[k] = struct{}{}
	}
	for _, raw := range paths {
		if currentCount+len(added) >= harness.MaxAttachmentsPerMessage {
			lastErr = fmt.Sprintf("单条消息最多上传 %d 个附件", harness.MaxAttachmentsPerMessage)
			break
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			lastErr = "无法解析文件路径：" + filepath.Base(trimmed)
			continue
		}
		clean := filepath.Clean(abs)
		if _, dup := seen[clean]; dup {
			continue
		}
		att, err := harness.InspectAttachment(clean)
		if err != nil {
			switch {
			case strings.Contains(err.Error(), "directory"):
				skippedDir = true
				if !skipDirs {
					lastErr = fmt.Sprintf("暂不支持上传文件夹：%s", filepath.Base(clean))
				}
			case strings.Contains(err.Error(), "20 MiB"):
				lastErr = fmt.Sprintf("附件超过 20 MiB 上限：%s", filepath.Base(clean))
			default:
				lastErr = fmt.Sprintf("无法读取附件 %s：%v", filepath.Base(clean), err)
			}
			continue
		}
		seen[filepath.Clean(att.Path)] = struct{}{}
		added = append(added, att)
	}
	return added, skippedDir, lastErr
}

func (c *StudioController) appendComposerAttachments(added []harness.Attachment, skippedDir bool, lastErr string) int {
	existing := c.existingAttachmentPaths()
	appended := 0
	for _, att := range added {
		if len(c.state.Composer.Attachments) >= harness.MaxAttachmentsPerMessage {
			if lastErr == "" {
				lastErr = fmt.Sprintf("单条消息最多上传 %d 个附件", harness.MaxAttachmentsPerMessage)
			}
			break
		}
		clean := filepath.Clean(att.Path)
		if _, dup := existing[clean]; dup {
			continue
		}
		existing[clean] = struct{}{}
		c.state.Composer.Attachments = append(c.state.Composer.Attachments, att)
		appended++
	}
	if lastErr != "" {
		c.state.ToastText = lastErr
		c.state.ToastOK = false
	} else if appended == 0 && skippedDir && c.state.ToastText == "" {
		c.state.ToastText = "暂不支持直接拖入文件夹，请选择具体文件或图片"
		c.state.ToastOK = false
	}
	return appended
}

func (c *StudioController) addComposerAttachmentsAsync(paths []string, skipDirs, preSkippedDir bool) {
	if len(paths) == 0 {
		if preSkippedDir && c.state.ToastText == "" {
			c.state.ToastText = "暂不支持直接拖入文件夹，请选择具体文件或图片"
			c.state.ToastOK = false
		}
		return
	}
	pathsCopy := append([]string(nil), paths...)
	existing := c.existingAttachmentPaths()
	curCount := len(c.state.Composer.Attachments)
	go func() {
		added, skippedDir, lastErr := inspectAttachmentPaths(pathsCopy, existing, curCount, skipDirs)
		c.postUI(func() {
			c.appendComposerAttachments(added, skippedDir || preSkippedDir, lastErr)
		})
	}()
}

func (c *StudioController) attachmentsDir() string {
	if c.st != nil {
		return c.st.AttachmentsDir()
	}
	return filepath.Join(os.TempDir(), "embermesh-attachments")
}

func savePastedImagePNGToDir(dir string, pngBytes []byte) (string, error) {
	if len(pngBytes) == 0 {
		return "", errors.New("empty clipboard image")
	}
	if len(pngBytes) > harness.MaxAttachmentBytes {
		return "", errors.New("粘贴的图片超过 20 MiB 上限")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建附件目录失败: %w", err)
	}
	outPath := filepath.Join(dir, store.NewID("paste")+".png")
	if err := os.WriteFile(outPath, pngBytes, 0o600); err != nil {
		return "", fmt.Errorf("保存粘贴截图失败: %w", err)
	}
	return outPath, nil
}

// tryPasteClipboardAttachments checks clipboard files first (Explorer/Finder copy),
// then clipboard screenshots (PNG), performing disk inspection and PNG persistence off the UI thread.
func (c *StudioController) tryPasteClipboardAttachments() bool {
	if paths, err := vapp.ClipboardFiles(); err == nil && len(paths) > 0 {
		c.addComposerAttachmentsAsync(paths, false, false)
		return true
	}
	if !vapp.HasClipboardImage() {
		return false
	}
	pngBytes, err := vapp.ClipboardImagePNG()
	if err != nil {
		if !errors.Is(err, vapp.ErrNoImage) {
			c.state.ToastText = "读取剪贴板图片失败：" + err.Error()
			c.state.ToastOK = false
			return true
		}
		return false
	}
	if len(pngBytes) == 0 {
		return false
	}
	if len(pngBytes) > harness.MaxAttachmentBytes {
		c.state.ToastText = "粘贴的图片超过 20 MiB 上限"
		c.state.ToastOK = false
		return true
	}
	dir := c.attachmentsDir()
	dataCopy := append([]byte(nil), pngBytes...)
	go func() {
		savedPath, saveErr := savePastedImagePNGToDir(dir, dataCopy)
		if saveErr != nil {
			c.postUI(func() {
				c.state.ToastText = saveErr.Error()
				c.state.ToastOK = false
			})
			return
		}
		att, inspErr := harness.InspectAttachment(savedPath)
		if inspErr != nil {
			c.postUI(func() {
				c.state.ToastText = fmt.Sprintf("无法读取附件 %s：%v", filepath.Base(savedPath), inspErr)
				c.state.ToastOK = false
			})
			return
		}
		c.postUI(func() {
			c.appendComposerAttachments([]harness.Attachment{att}, false, "")
		})
	}()
	return true
}

func (c *StudioController) hasBlockingModal() bool {
	return c.state.Overlays.HasBlockingModal() || c.state.AgentMgr.ColorDlgOpen
}

func (c *StudioController) handleFileDrop(ev gfx.FileDropEvent) gfx.EventResult {
	if c.hasBlockingModal() {
		return gfx.EventResult{}
	}
	switch ev.Phase {
	case gfx.FileDropOver:
		return gfx.EventResult{Handled: true}
	case gfx.FileDropDrop:
		filePaths := make([]string, 0, len(ev.Paths))
		skippedDir := false
		for i, p := range ev.Paths {
			if i < len(ev.Files) && ev.Files[i] != nil && ev.Files[i].IsDir() {
				skippedDir = true
				continue
			}
			filePaths = append(filePaths, p)
		}
		c.addComposerAttachmentsAsync(filePaths, true, skippedDir)
		return gfx.EventResult{Handled: true, Repaint: true}
	default:
		return gfx.EventResult{}
	}
}

func (c *StudioController) renderComposerAttachments(sp StudioPalette) {
	if len(c.state.Composer.Attachments) == 0 {
		return
	}
	workDir := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir)
	var index *worktree.WorkspaceFileIndex
	var indexRev uint64
	if workDir != "" {
		index, indexRev = c.workspaceFileIndexFor(workDir)
	}
	var removePath string
	ui.Flow().FillWidth().PadX(12).PadTop(10).PadBottom(2).Gap(6).Children(func() {
		for _, item := range c.state.Composer.Attachments {
			att := item
			name := att.Name
			if name == "" {
				name = filepath.Base(att.Path)
			}
			relPath, canOpen := c.resolveCachedAttachmentRelPath(workDir, index, indexRev, att.Path)
			icon := emui.IconFileText
			iconCol := sp.Ink3
			if att.Kind == "image" {
				icon = emui.IconImage
				iconCol = sp.AccSky
			}
			nameCol := sp.Ink1
			if canOpen {
				nameCol = sp.AccSky
			}
			ui.Row().Height(26).MaxWidth(250).PadX(4).Radius(8).Items(ui.Center).Gap(3).
				Background(sp.BgPill).Border(1, sp.LineSubtle).
				Children(func() {
					body := ui.Row().Height(20).PadX(4).Radius(6).Items(ui.Center).Gap(5).Clip()
					if canOpen {
						body.Hit(ui.ID(), "预览待发送附件 "+name).
							Tooltip("在右侧面板查看 " + relPath).
							Hover(ui.Look{}.Background(sp.BgHover))
					}
					body.Children(func() {
						ui.Icon(icon).Size(12, 12).Color(iconCol).Shrink(0)
						ui.Text(name).FontSize(11).Weight(gfx.WeightMedium).Color(nameCol).Ellipsis()
						if att.SizeBytes > 0 {
							ui.Text(formatAttachmentSize(att.SizeBytes)).FontSize(11).Color(sp.Ink3).Shrink(0)
						}
					})
					if canOpen && body.Clicked() {
						c.openWorkspaceFileInInspector(relPath, 0, false)
					}
					rmBtn := ui.Row().Size(16, 16).Center().Radius(4).Shrink(0).
						Hit(ui.ID(), "移除附件 "+name).
						Tooltip("移除附件").
						Hover(ui.Look{}.Background(sp.BgHover))
					rmBtn.Children(func() {
						ui.Icon(emui.IconClose).Size(10, 10).Color(sp.Ink3)
					})
					if rmBtn.Clicked() {
						removePath = att.Path
					}
				})
		}
	})
	if removePath != "" {
		c.removeComposerAttachment(removePath)
	}
}

func (c *StudioController) renderMessageAttachments(sp StudioPalette, atts []harness.Attachment) {
	if len(atts) == 0 {
		return
	}
	workDir := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir)
	var index *worktree.WorkspaceFileIndex
	var indexRev uint64
	if workDir != "" {
		index, indexRev = c.workspaceFileIndexFor(workDir)
	}
	ui.Flow().Gap(6).Children(func() {
		for _, item := range atts {
			att := item
			icon := emui.IconFileText
			iconCol := sp.Ink3
			if att.Kind == "image" {
				icon = emui.IconImage
				iconCol = sp.AccSky
			}
			name := att.Name
			if name == "" {
				name = filepath.Base(att.Path)
			}
			relPath, canOpen := c.resolveCachedAttachmentRelPath(workDir, index, indexRev, att.Path)
			nameCol := sp.Ink1
			chip := ui.Row().Height(24).MaxWidth(240).PadX(8).Radius(7).Items(ui.Center).Gap(5).
				Background(sp.BgPill).Border(1, sp.LineSubtle)
			if canOpen {
				nameCol = sp.AccSky
				chip.Hit(ui.ID(), "打开消息附件 "+name).
					Tooltip("在右侧面板查看 " + relPath).
					Hover(ui.Look{}.Background(sp.TintSky))
			}
			chip.Children(func() {
				ui.Icon(icon).Size(11.5, 11.5).Color(iconCol).Shrink(0)
				ui.Text(name).FontSize(11).Weight(gfx.WeightMedium).Color(nameCol).Ellipsis()
				if att.SizeBytes > 0 {
					ui.Text(formatAttachmentSize(att.SizeBytes)).FontSize(11).Color(sp.Ink3).Shrink(0)
				}
			})
			if canOpen && chip.Clicked() {
				c.openWorkspaceFileInInspector(relPath, 0, false)
			}
		}
	})
}
