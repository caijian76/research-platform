package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"research-platform/backend/internal/models"
)

var (
	storageNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	invalidNameRe = regexp.MustCompile(`[^a-z0-9]+`)
)

// storageOwnerName 把用户名规范化为可用于 PVC 名称的前缀：
// 用户名允许大写、下划线和点，这里统一转小写并把非法字符替换为连字符。
func storageOwnerName(username string) string {
	out := strings.Trim(invalidNameRe.ReplaceAllString(strings.ToLower(username), "-"), "-")
	if out == "" {
		return "user"
	}
	return out
}

func storagePVCName(username, name string) string {
	return storageOwnerName(username) + "-" + name
}

func validStorageName(name string) bool {
	if len(name) < 2 || len(name) > 32 {
		return false
	}
	return storageNameRe.MatchString(name)
}

func (s *Server) decorateSharedStorages(ctx context.Context, list []models.SharedStorage) {
	for i := range list {
		status, err := s.kube.SharedStorageState(ctx, list[i].Namespace, list[i].PVCName)
		if err != nil {
			list[i].Status = "unknown"
			continue
		}
		list[i].Status = status
	}
}

func (s *Server) handleListSharedStorages(w http.ResponseWriter, r *http.Request, u *models.User) {
	if u.IsPlatformAdmin {
		writeError(w, http.StatusForbidden, "平台管理员不提供共享存储功能")
		return
	}
	list, err := s.db.ListSharedStoragesByUser(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.decorateSharedStorages(r.Context(), list)
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateSharedStorage(w http.ResponseWriter, r *http.Request, u *models.User) {
	if u.IsPlatformAdmin {
		writeError(w, http.StatusForbidden, "平台管理员不提供共享存储功能")
		return
	}
	var req struct {
		Name   string `json:"name"`
		SizeGi int64  `json:"size_gi"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if !validStorageName(name) {
		writeError(w, http.StatusBadRequest, "存储名称只能包含小写字母、数字和连字符，长度 2-32，且以字母或数字开头结尾")
		return
	}
	if req.SizeGi <= 0 {
		writeError(w, http.StatusBadRequest, "共享存储大小必须大于 0 GiB")
		return
	}

	memberships, err := s.db.ListUserMemberships(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(memberships) == 0 {
		writeError(w, http.StatusForbidden, "您尚未加入任何单位，请联系管理员")
		return
	}
	if len(memberships) > 1 {
		writeError(w, http.StatusBadRequest, "您隶属于多个单位，系统无法自动确定所属单位，请联系管理员")
		return
	}
	membership := memberships[0]
	if membership.StorageGi <= 0 {
		writeError(w, http.StatusForbidden, "二级管理员尚未为您分配存储额度")
		return
	}
	unit, err := s.db.GetUnit(r.Context(), membership.UnitID)
	if err != nil {
		writeError(w, http.StatusNotFound, "单位不存在")
		return
	}
	if unit.Disabled {
		writeError(w, http.StatusBadRequest, "该单位已被禁用")
		return
	}

	userUsage, err := s.db.UsageByUser(r.Context(), unit.ID, u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if userUsage.StorageGi+req.SizeGi > membership.StorageGi {
		writeError(w, http.StatusBadRequest, "共享存储容量将超出您的个人存储上限")
		return
	}
	unitUsage, err := s.db.UsageByUnit(r.Context(), unit.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if unitUsage.StorageGi+req.SizeGi > unit.StorageGi {
		writeError(w, http.StatusBadRequest, "共享存储容量将超出单位存储上限，请联系平台管理员")
		return
	}

	exists, err := s.db.SharedStorageNameExists(r.Context(), u.ID, name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if exists {
		writeError(w, http.StatusConflict, "已存在同名共享存储，请更换名称")
		return
	}
	pvcName := storagePVCName(u.Username, name)
	if taken, err := s.db.SharedStoragePVCExists(r.Context(), unit.Namespace, pvcName); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	} else if taken {
		writeError(w, http.StatusConflict, "生成的 PVC 名称已被占用，请更换存储名称")
		return
	}
	if taken, err := s.db.EnvironmentPVCExists(r.Context(), unit.Namespace, pvcName); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	} else if taken {
		writeError(w, http.StatusConflict, "生成的 PVC 名称与环境根文件系统冲突，请更换存储名称")
		return
	}

	rec, err := s.db.CreateSharedStorage(r.Context(), &models.SharedStorage{
		UserID:    u.ID,
		UnitID:    unit.ID,
		Name:      name,
		PVCName:   pvcName,
		Namespace: unit.Namespace,
		SizeGi:    req.SizeGi,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "保存共享存储记录失败: "+err.Error())
		return
	}
	if err := s.kube.CreateSharedStoragePVC(r.Context(), unit.Namespace, pvcName, storageOwnerName(u.Username), req.SizeGi); err != nil {
		_ = s.db.DeleteSharedStorageRow(r.Context(), rec.ID)
		writeError(w, http.StatusInternalServerError, "创建共享存储 PVC 失败: "+err.Error())
		return
	}
	s.db.Audit(r.Context(), u.ID, u.Username, "create_shared_storage", rec.Name, unit.Namespace+"/"+pvcName)
	if status, err := s.kube.SharedStorageState(r.Context(), unit.Namespace, pvcName); err == nil {
		rec.Status = status
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleUpdateSharedStorage(w http.ResponseWriter, r *http.Request, u *models.User) {
	if u.IsPlatformAdmin {
		writeError(w, http.StatusForbidden, "平台管理员不提供共享存储功能")
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := s.db.GetSharedStorage(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "共享存储不存在")
		return
	}
	if rec.UserID != u.ID {
		writeError(w, http.StatusForbidden, "无权编辑该共享存储")
		return
	}
	var req struct {
		SizeGi int64 `json:"size_gi"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.SizeGi <= rec.SizeGi {
		writeError(w, http.StatusBadRequest, "共享存储只能扩容，不能缩小或保持不变")
		return
	}
	membership, err := s.db.GetMembership(r.Context(), rec.UnitID, u.ID)
	if err != nil {
		writeError(w, http.StatusForbidden, "您不属于该共享存储所属单位")
		return
	}
	unit, err := s.db.GetUnit(r.Context(), rec.UnitID)
	if err != nil {
		writeError(w, http.StatusNotFound, "单位不存在")
		return
	}
	if unit.Disabled {
		writeError(w, http.StatusBadRequest, "该单位已被禁用")
		return
	}
	delta := req.SizeGi - rec.SizeGi
	oldSize := rec.SizeGi
	userUsage, err := s.db.UsageByUser(r.Context(), rec.UnitID, u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if userUsage.StorageGi+delta > membership.StorageGi {
		writeError(w, http.StatusBadRequest, "扩容后将超出您的个人存储上限")
		return
	}
	unitUsage, err := s.db.UsageByUnit(r.Context(), rec.UnitID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if unitUsage.StorageGi+delta > unit.StorageGi {
		writeError(w, http.StatusBadRequest, "扩容后将超出单位存储上限，请联系平台管理员")
		return
	}
	if err := s.kube.ResizePVC(r.Context(), rec.Namespace, rec.PVCName, req.SizeGi); err != nil {
		writeError(w, http.StatusInternalServerError, "扩容共享存储失败: "+err.Error())
		return
	}
	if err := s.db.UpdateSharedStorageSize(r.Context(), rec.ID, req.SizeGi); err != nil {
		writeError(w, http.StatusInternalServerError, "更新共享存储容量失败: "+err.Error())
		return
	}
	rec.SizeGi = req.SizeGi
	if status, err := s.kube.SharedStorageState(r.Context(), rec.Namespace, rec.PVCName); err == nil {
		rec.Status = status
	}
	s.db.Audit(r.Context(), u.ID, u.Username, "update_shared_storage", rec.Name, fmt.Sprintf("%s: %dGi -> %dGi", rec.PVCName, oldSize, req.SizeGi))
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleDeleteSharedStorage(w http.ResponseWriter, r *http.Request, u *models.User) {
	if u.IsPlatformAdmin {
		writeError(w, http.StatusForbidden, "平台管理员不提供共享存储功能")
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := s.db.GetSharedStorage(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "共享存储不存在")
		return
	}
	if rec.UserID != u.ID {
		writeError(w, http.StatusForbidden, "无权删除该共享存储")
		return
	}
	used, err := s.db.CountEnvironmentsUsingSharedStorage(r.Context(), rec.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if used > 0 {
		writeError(w, http.StatusConflict, "该共享存储仍被环境挂载，请先解除挂载后再删除")
		return
	}
	if err := s.kube.DeleteSharedStoragePVC(r.Context(), rec.Namespace, rec.PVCName); err != nil {
		writeError(w, http.StatusInternalServerError, "删除共享存储 PVC 失败: "+err.Error())
		return
	}
	if err := s.db.DeleteSharedStorageRow(r.Context(), rec.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.db.Audit(r.Context(), u.ID, u.Username, "delete_shared_storage", rec.Name, rec.Namespace+"/"+rec.PVCName)
	writeJSON(w, http.StatusOK, map[string]string{"message": "共享存储已删除"})
}

// handleListEnvSharedStorages 返回某个环境所属用户可挂载的共享存储，
// 供二级管理员/平台管理员编辑他人环境时选择。
func (s *Server) handleListEnvSharedStorages(w http.ResponseWriter, r *http.Request, u *models.User) {
	env := s.getEnvForAction(w, r, u)
	if env == nil {
		return
	}
	list, err := s.db.ListSharedStoragesByUser(r.Context(), env.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.decorateSharedStorages(r.Context(), list)
	writeJSON(w, http.StatusOK, list)
}
