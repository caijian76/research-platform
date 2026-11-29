<template>
  <div class="page">
    <div class="page-header">
      <div>
        <h2 class="page-title">容器模板管理</h2>
        <p class="page-sub">定义科研环境使用的镜像、推荐最小规格与 SSH / noVNC / Coder Server / Jupyter 服务端口；根文件系统模式由用户创建环境时自选</p>
      </div>
      <el-button type="primary" @click="openCreate"><el-icon><Plus /></el-icon>&nbsp;新建模板</el-button>
    </div>

    <div class="panel">
      <el-table :data="templates" v-loading="loading">
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <el-tag size="small" :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '启用' : '停用' }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="模板" min-width="220">
          <template #default="{ row }">
            <div style="font-weight: 600">{{ row.name }}</div>
            <el-tooltip v-if="row.description" placement="top" effect="light" :show-after="200">
              <template #content>
                <div style="max-width: 480px; max-height: 320px; overflow: auto; white-space: pre-line; line-height: 1.6; word-break: break-word;">{{ row.description }}</div>
              </template>
              <div class="small muted desc-cell">{{ row.description }}</div>
            </el-tooltip>
            <div v-else class="small muted">-</div>
          </template>
        </el-table-column>
        <el-table-column label="镜像" min-width="220">
          <template #default="{ row }"><span class="mono">{{ row.image }}</span></template>
        </el-table-column>
        <el-table-column label="推荐最小规格" width="190">
          <template #default="{ row }">
            {{ cpuCores(row.cpu_milli) }} 核 / {{ memGiB(row.mem_mi) }} GiB / {{ gi(row.storage_gi) }} GiB
          </template>
        </el-table-column>
        <el-table-column label="端口" width="120">
          <template #default="{ row }">22→{{ row.ssh_port }} / {{ row.vnc_port }}</template>
        </el-table-column>
        <el-table-column label="操作" width="150" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
            <el-button link type="danger" @click="remove(row)">删除</el-button>
          </template>
        </el-table-column>
      </el-table>
      <el-empty v-if="!loading && !templates.length" description="暂无模板" />
    </div>

    <el-dialog v-model="dialog" :title="editing ? '编辑模板' : '新建模板'" width="620px" destroy-on-close>
      <el-form :model="form" label-width="140px">
        <el-form-item label="模板名称" required>
          <el-input v-model="form.name" maxlength="60" />
        </el-form-item>
        <el-form-item label="描述">
          <el-input v-model="form.description" type="textarea" :rows="4" maxlength="1000" show-word-limit />
        </el-form-item>
        <el-form-item label="容器镜像" required>
          <el-input v-model="form.image" placeholder="例如 research-workspace:22.04" />
        </el-form-item>
        <el-form-item label="推荐最小 CPU" required>
          <el-input-number v-model="form.cpu_cores" :min="0.1" :step="0.5" :precision="1" /><span class="unit">核</span>
        </el-form-item>
        <el-form-item label="推荐最小内存" required>
          <el-input-number v-model="form.mem_gib" :min="0.25" :step="0.5" :precision="1" /><span class="unit">GiB</span>
        </el-form-item>
        <el-form-item label="推荐最小存储" required>
          <el-input-number v-model="form.storage_gib" :min="1" :step="1" :precision="0" /><span class="unit">GiB</span>
          <div class="small muted" style="width: 100%; margin-top: 4px">
            用户创建持久化环境时的推荐最小容量；临时模式不占用存储配额
          </div>
        </el-form-item>
        <el-form-item label="SSH 服务端口" required>
          <el-input-number v-model="form.ssh_port" :min="1" :max="65535" />
        </el-form-item>
        <el-form-item label="noVNC 服务端口" required>
          <el-input-number v-model="form.vnc_port" :min="1" :max="65535" />
        </el-form-item>
        <el-form-item label="Coder Server 服务端口" required>
          <el-input-number v-model="form.coder_port" :min="1" :max="65535" />
        </el-form-item>
        <el-form-item label="Jupyter 服务端口" required>
          <el-input-number v-model="form.jupyter_port" :min="1" :max="65535" />
        </el-form-item>
        <el-form-item label="状态">
          <el-switch v-model="form.enabled" active-text="启用" inactive-text="停用" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialog = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="save">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup>
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import api from '@/api'
import { onEvent } from '@/ws'
import { cpuCores, memGiB, gi } from '@/utils'

const templates = ref([])
const loading = ref(false)
const dialog = ref(false)
const editing = ref(null)
const saving = ref(false)
const form = reactive({
  name: '', description: '', image: 'research-workspace:22.04',
  cpu_cores: 2, mem_gib: 4, storage_gib: 10, ssh_port: 22, vnc_port: 6901, coder_port: 6063, jupyter_port: 8888, enabled: true
})

async function load(silent = false) {
  if (!silent) loading.value = true
  try {
    templates.value = await api.get('/admin/templates')
  } finally {
    if (!silent) loading.value = false
  }
}

function openCreate() {
  editing.value = null
  Object.assign(form, {
    name: '', description: '', image: 'research-workspace:22.04',
    cpu_cores: 2, mem_gib: 4, storage_gib: 10, ssh_port: 22, vnc_port: 6901, coder_port: 6063, jupyter_port: 8888, enabled: true
  })
  dialog.value = true
}

function openEdit(row) {
  editing.value = row
  Object.assign(form, {
    name: row.name,
    description: row.description,
    image: row.image,
    cpu_cores: Number(row.cpu_milli) / 1000,
    mem_gib: Number(row.mem_mi) / 1024,
    storage_gib: Number(row.storage_gi) || 10,
    ssh_port: row.ssh_port,
    vnc_port: row.vnc_port,
    coder_port: Number(row.coder_port) || 6063,
    jupyter_port: Number(row.jupyter_port) || 8888,
    enabled: row.enabled
  })
  dialog.value = true
}

async function save() {
  if (Number(form.storage_gib) <= 0) {
    ElMessage.warning('推荐最小存储必须大于 0')
    return
  }
  const payload = {
    name: form.name,
    description: form.description,
    image: form.image,
    rootpv: true,
    ephemeral: true,
    cpu_milli: Math.round(Number(form.cpu_cores) * 1000),
    mem_mi: Math.round(Number(form.mem_gib) * 1024),
    storage_gi: Math.round(Number(form.storage_gib)),
    ssh_port: Number(form.ssh_port),
    vnc_port: Number(form.vnc_port),
    coder_port: Number(form.coder_port),
    jupyter_port: Number(form.jupyter_port),
    enabled: form.enabled
  }
  if (!payload.name || !payload.image) {
    ElMessage.warning('请填写模板名称和镜像')
    return
  }
  saving.value = true
  try {
    if (editing.value) {
      await api.patch(`/admin/templates/${editing.value.id}`, payload)
      ElMessage.success('模板已更新')
    } else {
      await api.post('/admin/templates', payload)
      ElMessage.success('模板已创建')
    }
    dialog.value = false
    await load()
  } finally {
    saving.value = false
  }
}

async function remove(row) {
  try {
    await ElMessageBox.confirm(`确定删除模板「${row.name}」吗？已创建的环境不受影响。`, '删除模板',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' })
    await api.delete(`/admin/templates/${row.id}`)
    ElMessage.success('模板已删除')
    await load()
  } catch {}
}

onMounted(load)
onEvent('templates', () => load(true).catch(() => {}))
</script>

<style scoped>
.unit { margin-left: 8px; color: #6b7280; font-size: 13px; }
.desc-cell {
  white-space: pre-line; line-height: 1.5; word-break: break-word; cursor: help;
  display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 3; overflow: hidden;
}
</style>