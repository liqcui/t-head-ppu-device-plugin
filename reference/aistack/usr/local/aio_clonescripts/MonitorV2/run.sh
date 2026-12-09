#!/bin/bash

# 获取当前系统架构
ARCH=$(uname -m)
echo "-----Current System Architecture: $ARCH--------"

# 获取当前脚本的目录
current_dir="$(dirname "$(realpath "${BASH_SOURCE[0]}")")"

log_path="$current_dir/MonitorV2_start.log"
GPU_EXPORTER_PORT=9410

echo "--------- 1. 删除之前Monitor包 -----------" >> "$log_path"
old_monitor_package="/usr/local/aio_clonescripts/Monitor"
if [ -d "$old_monitor_package" ]; then  # 修正变量引用问题
  echo "Monitor包存在 需要删除之前的数据" >> "$log_path"

  # 停止并移除旧服务（如果有）
  for service in $(systemctl list-units --full --no-legend | grep -E 'node_exporter|gpu_exporter|pushgateway|prometheus' | awk '{print $1}'); do
    sudo systemctl stop "$service" && sudo systemctl disable "$service" >> "$log_path" 2>&1
  done

  # 删除旧文件和残留服务文件
  sudo rm -rf "$old_monitor_package" >> "$log_path" 2>&1
  sudo rm -f /usr/lib/systemd/system/{node_exporter,gpu_exporter,pushgateway,prometheus}.service >> "$log_path" 2>&1
  sudo rm -f /etc/systemd/system/{node_exporter,gpu_exporter,pushgateway,prometheus}.service >> "$log_path" 2>&1

  echo "旧Monitor包及其组件已删除" >> "$log_path"
fi

echo "--------- 2. 启动node-exporter -----------" >> "$log_path"
node_exporter="$current_dir/node_exporter.linux-amd64"
if [[ "$ARCH" == "aarch64" || "$ARCH" == "arm64" ]]; then
  node_exporter="$current_dir/node_exporter.linux-arm64"
fi

if [ -f "$node_exporter" ]; then
    echo "找到 node_exporter，准备创建 systemd 服务..." >> "$log_path"

    # 确保日志目录存在
    if [ ! -d "/var/log/node_exporter" ]; then
        sudo mkdir -p /var/log/node_exporter
        echo "创建日志目录 /var/log/node_exporter" >> "$log_path"
    fi

    # 创建 systemd 服务文件
    echo "[Unit]
Description=Node Exporter
Documentation=Prometheus Node Exporter
After=network.target

[Service]
User=root
ExecStart=$node_exporter --web.listen-address=127.0.0.1:19101 --web.config.file=$current_dir/config.yml
Restart=always
RestartSec=5s

StandardOutput=append:/var/log/node_exporter/node_exporter.log
StandardError=append:/var/log/node_exporter/node_exporter.log

[Install]
WantedBy=multi-user.target" | sudo tee /etc/systemd/system/node_exporter.service > /dev/null

    # 重新加载 systemd
    sudo systemctl daemon-reload
    sudo systemctl enable --now node_exporter >> "$log_path" 2>&1
    sudo systemctl restart node_exporter >> "$log_path" 2>&1
    echo "node-exporter $(if systemctl is-active --quiet node_exporter; then echo 成功; else echo 失败; fi)启动" >> "$log_path"
else
    echo "未找到node_exporter" >> "$log_path"
fi


echo "--------- 3. 启gpu-exporter -----------" >> "$log_path"
function log {
    echo "$1" >> "$log_path" # 正确记录传递的参数
}

function create_service {
    local service_name="$1"
    local exec_command="$2"
    local bms_node_exporter_config="$3"

    # 确保日志目录存在
    if [ ! -d "/var/log/$service_name" ]; then
        sudo mkdir -p /var/log/$service_name
        echo "创建日志目录 /var/log/$service_name" >> "$log_path"
    fi

    cat << EOF >/usr/lib/systemd/system/"$service_name".service
[Unit]
Description=$service_name
Documentation=https://prometheus.io/docs/introduction/overview
After=network-online.target remote-fs.target nss-lookup.target
Wants=network-online.target

[Service]
Environment="DCU_EXPORTER_LISTEN=$GPU_EXPORTER_PORT"
Type=simple
ExecStart=$exec_command $bms_node_exporter_config
ExecReload=/bin/kill -s HUP \$MAINPID
ExecStop=/bin/kill -s TERM \$MAINPID
Restart=always

StandardOutput=append:/var/log/$service_name/$service_name.log
StandardError=append:/var/log/$service_name/$service_name.log

[Install]
WantedBy=multi-user.target
EOF
}

function create_biren_service {
    local service_name="$1"
    local exec_command="$2"
    local exec_args="$3"
    local ld_library_path="$4"

    if [ ! -d "/var/log/$service_name" ]; then
        sudo mkdir -p /var/log/$service_name
        echo "创建日志目录 /var/log/$service_name" >> "$log_path"
    fi

    cat << EOF >/usr/lib/systemd/system/"$service_name".service
[Unit]
Description=$service_name (biren br-dcgm-exporter)
After=network-online.target remote-fs.target nss-lookup.target
Wants=network-online.target

[Service]
Environment="LD_LIBRARY_PATH=$ld_library_path"
Environment="LISTEN_ADDRESS=127.0.0.1:${GPU_EXPORTER_PORT}"
Type=simple
ExecStart=$exec_command $exec_args
ExecReload=/bin/kill -s HUP \$MAINPID
ExecStop=/bin/kill -s TERM \$MAINPID
Restart=always

StandardOutput=append:/var/log/$service_name/$service_name.log
StandardError=append:/var/log/$service_name/$service_name.log

[Install]
WantedBy=multi-user.target
EOF
}

# 判定是否为 runD 场景：任意一张 PPU（vendor 0x1ded, class 0x0302*）绑定到 vfio-pci。
# 口径与 AIStack HasAnyVFIOPPUCards 一致。PPU 直通给 runD 后宿主驱动已剥离，宿主 exporter 采不到数据。
function has_any_vfio_ppu {
    local pci_root="${1:-/sys/bus/pci/devices}"
    local dev vendor class driver

    for dev in "$pci_root"/*; do
        [ -r "$dev/vendor" ] || continue
        vendor="$(cat "$dev/vendor")"
        case "$vendor" in
            0x1ded|0x1DED) ;;
            *) continue ;;
        esac

        class="$(cat "$dev/class" 2>/dev/null)"
        case "$class" in
            0x0302*) ;;
            *) continue ;;
        esac

        [ -L "$dev/driver" ] || continue
        driver="$(basename "$(readlink -f "$dev/driver")")"
        if [ "$driver" = "vfio-pci" ]; then
            log "PPU $(basename "$dev") is bound to vfio-pci"
            return 0
        fi
    done

    return 1
}

start_gpu_exporter() {
    log "Checking for GPUs..."

    if [ "$(sudo lspci | grep -i NVIDIA | grep controller | wc -l)" -gt 0 ]; then
        log "NVIDIA GPU detected, starting dcgm-exporter on ${GPU_EXPORTER_PORT}..."
        gpu_exporter="$current_dir/dcgm-exporter"
        gpu_exporter_config="-a 127.0.0.1:${GPU_EXPORTER_PORT} -f $current_dir/new-dcgm-metrics.csv"
        create_service "gpu_exporter" "$gpu_exporter $gpu_exporter_config"

    elif [ "$(sudo lspci -nn |grep -i -E '6210|55b7|6320'| wc -l)" -gt 0 ]; then
        if ! lsof -i:"${GPU_EXPORTER_PORT}" &> /dev/null; then
            log "No service is running on port ${GPU_EXPORTER_PORT}, starting dcu-exporter..."
            gpu_exporter="$current_dir/dcu_exporter_starter.sh"
            gpu_exporter_config="$current_dir/dcu-exporter-v2"
            # /bin/bash -c 'source /opt/hyhal/env.sh && exec /path/to/your/command'
            create_service "gpu_exporter" "$gpu_exporter $gpu_exporter_config"
        else
            log "A service is already running on port ${GPU_EXPORTER_PORT}. Skipping dcu-exporter deployment."
        fi

    elif [ "$(sudo lspci -nn | grep -i -E 'd802|d803' | wc -l)" -gt 0 ]; then
        if ! lsof -i:"${GPU_EXPORTER_PORT}" &> /dev/null; then
            log "No service is running on port ${GPU_EXPORTER_PORT}, starting npu-exporter..."
            gpu_exporter="$current_dir/npu-exporter"
            gpu_exporter_config="-port=${GPU_EXPORTER_PORT} -ip=127.0.0.1"
            create_service "gpu_exporter" "$gpu_exporter $gpu_exporter_config"
        else
            log "A service is already running on port ${GPU_EXPORTER_PORT}. Skipping npu-exporter deployment."
        fi

    elif [ "$(sudo lspci -nn |grep -i -E '6001|1ded:6005' |grep controller|wc -l)" -gt 0 ]; then
        if has_any_vfio_ppu; then
            log "runD detected (PPU bound to vfio-pci), gpu_exporter is managed by the rund package. Skipping host pg-exporter."
            return 0
        fi
        log "PG detected, starting pg-exporter on ${GPU_EXPORTER_PORT}..."
        gpu_exporter="$current_dir/pg-exporter"
        gpu_exporter_config="-a 127.0.0.1:${GPU_EXPORTER_PORT} -f $current_dir/pg-metrics.csv"
        create_service "gpu_exporter" "$gpu_exporter $gpu_exporter_config"

    elif [ "$(sudo lspci -nn |grep -i '1d22:3688'|wc -l)" -gt 0 ]; then
        log "XPU detected, starting xpu_exporter on ${GPU_EXPORTER_PORT}..."
        gpu_exporter="$current_dir/xpu_exporter"
        gpu_exporter_config="--web.listen-address=127.0.0.1:${GPU_EXPORTER_PORT}"
        create_service "gpu_exporter" "$gpu_exporter $gpu_exporter_config"
    elif [ "$(sudo lspci -nn |grep -i '9999' |wc -l)" -gt 0 ]; then
            log "MX C550 detected, starting mx-exporter on ${GPU_EXPORTER_PORT}..."
            gpu_exporter="$current_dir/mx-exporter"
            gpu_exporter_config="-p ${GPU_EXPORTER_PORT}"
            create_service "gpu_exporter" "$gpu_exporter $gpu_exporter_config"

    elif [ "$(sudo lspci -nn | grep -i '1ee0:0004' | wc -l)" -gt 0 ]; then
        if ! lsof -i:"${GPU_EXPORTER_PORT}" &> /dev/null; then
            log "Biren GPU detected, starting br-dcgm-exporter on ${GPU_EXPORTER_PORT}..."
            gpu_exporter="$current_dir/br-dcgm-exporter"
            # --port overrides LISTEN_ADDRESS with a wildcard address; use the service environment instead.
            gpu_exporter_config="--config $current_dir/br-dcgm-config.json --metrics $current_dir/br-dcgm-metrics.csv"
            create_biren_service "gpu_exporter" "$gpu_exporter" "$gpu_exporter_config" "/usr/local/birensupa/sudcgm/latest/biren-dcgm/lib"
        else
            log "A service is already running on port ${GPU_EXPORTER_PORT}. Skipping biren-exporter deployment."
        fi
    else
        log "No supported GPU detected."
    fi

    systemctl daemon-reload || log_and_exit "daemon-reload failed"
    systemctl enable gpu_exporter || log_and_exit "enable gpu_exporter failed"
    systemctl restart gpu_exporter || log_and_exit "start gpu_exporter failed"
}
start_gpu_exporter

echo "--------- 4. 启动 Pushgateway 服务 -----------" >> "$log_path"
pushgateway_exec="$current_dir/pushgateway_AMD64"
if [[ "$ARCH" == "aarch64" || "$ARCH" == "arm64" ]]; then
  pushgateway_exec="$current_dir/pushgateway_ARM64"
fi

if [ -f "$pushgateway_exec" ] && [ -f "$current_dir/config.yml" ]; then
echo "找到 pushgateway 可执行文件和配置文件，准备创建 systemd 服务..." >> "$log_path"

    # 确保日志目录存在
    if [ ! -d "/var/log/pushgateway" ]; then
        sudo mkdir -p /var/log/pushgateway
        echo "创建日志目录 /var/log/pushgateway" >> "$log_path"
    fi

    # 创建 systemd 服务文件
    echo "[Unit]
Description=Pushgateway
Documentation=Pushgateway
After=network.target

[Service]
User=root
ExecStart=$pushgateway_exec --web.listen-address=127.0.0.1:9091 --web.config.file=$current_dir/config.yml
Restart=always
RestartSec=5s

StandardOutput=append:/var/log/pushgateway/pushgateway.log
StandardError=append:/var/log/pushgateway/pushgateway.log

[Install]
WantedBy=multi-user.target" | sudo tee /usr/lib/systemd/system/pushgateway.service > /dev/null

    # 重新加载 systemd
    sudo systemctl daemon-reload
    sudo systemctl enable --now pushgateway >> "$log_path" 2>&1
    sudo systemctl restart pushgateway
    echo "Pushgateway $(if systemctl is-active --quiet pushgateway; then echo 成功; else echo 失败; fi)启动" >> "$log_path"
else
    echo "pushgateway配置不完整" >> "$log_path"
fi


echo "--------- 5. 检查并迁移Prometheus数据 -----------" >> "$log_path"

# 迁移相关变量
old_data_path="/data"
new_data_path="/usr/local/aio-monitor/prometheus-data"
migration_flag="$new_data_path/.migration_completed"

# 先检查并创建新目录（如果不存在）
if [ ! -d "$new_data_path" ]; then
    echo "新数据目录不存在，创建目录: $new_data_path" >> "$log_path"
    sudo mkdir -p "$new_data_path"
    if [ $? -eq 0 ]; then
        echo "新数据目录创建成功" >> "$log_path"
    else
        echo "新数据目录创建失败！" >> "$log_path"
        echo "由于目录创建失败，脚本终止执行。" >> "$log_path"
        exit 1
    fi
else
    echo "新数据目录已存在: $new_data_path" >> "$log_path"
fi

# 检查是否需要迁移
if [ -d "$old_data_path" ] && [ -n "$(ls -A "$old_data_path" 2>/dev/null)" ] && [ ! -f "$migration_flag" ]; then
    echo "检测到旧数据目录且包含数据，开始迁移..." >> "$log_path"
    
    echo "正在计算源数据大小，请稍候..." >> "$log_path"
    
    # 计算源目录大小 (bytes)
    # 使用 sudo 确保能读取所有文件，awk '{print $1}' 提取数字部分
    source_size=$(sudo du -sb "$old_data_path" | awk '{print $1}')
    
    # 获取目标目录所在分区的可用空间 (bytes)
    # -B1 强制单位为字节，awk '{print $4}' 提取 Available 列
    target_avail=$(df -B1 "$new_data_path" | tail -1 | awk '{print $4}')
    
    # 打印日志方便调试
    echo "源数据大小: $((source_size/1024/1024)) MB" >> "$log_path"
    echo "目标剩余空间: $((target_avail/1024/1024)) MB" >> "$log_path"

    # 判断逻辑：如果 (源大小 + 10%缓冲) > 目标可用空间，则报错
    # bash 不支持浮点运算，所以我们用整数乘法：source * 11 / 10
    required_space=$((source_size * 11 / 10))
    
    if [ "$required_space" -gt "$target_avail" ]; then
        echo "❌ 错误：目标磁盘空间不足！" >> "$log_path"
        echo "需要空间(含10%缓冲): $((required_space/1024/1024)) MB" >> "$log_path"
        echo "实际可用空间: $((target_avail/1024/1024)) MB" >> "$log_path"
        exit 1
    else
        echo "磁盘空间检查通过，准备迁移..." >> "$log_path"
    fi
        
    # 停止Prometheus服务（如果正在运行）
    if systemctl is-active --quiet prometheus 2>/dev/null; then
        echo "停止Prometheus服务..." >> "$log_path"
        sudo systemctl stop prometheus >> "$log_path" 2>&1
    fi
    
    # 迁移数据
    echo "迁移数据从 $old_data_path 到 $new_data_path.." >> "$log_path"
    sudo cp -av "$old_data_path/"* "$new_data_path/" >> "$log_path" 2>&1
    
    # 验证迁移结果
    if [ $? -eq 0 ]; then
        echo "数据迁移成功，创建迁移标记..." >> "$log_path"
        sudo touch "$migration_flag"
    else
        echo "数据迁移失败！" >> "$log_path"
        echo "由于数据迁移失败，正在恢复Prometheus服务..." >> "$log_path"
        
        # 恢复Prometheus服务
        sudo systemctl restart prometheus >> "$log_path" 2>&1
        if [ $? -eq 0 ]; then
            echo "Prometheus服务已恢复" >> "$log_path"
        else
            echo "Prometheus服务恢复失败" >> "$log_path"
        fi
        
        echo "由于数据迁移失败，脚本终止执行。" >> "$log_path"
        exit 1
    fi
else
    if [ -f "$migration_flag" ]; then
        echo "检测到迁移已完成标记，跳过迁移步骤。" >> "$log_path"
    else
        echo "未检测到旧数据目录或目录为空，无需迁移。" >> "$log_path"
        sudo touch "$migration_flag"
    fi
fi

echo "--------- 6. 启动 Prometheus 服务 -----------" >> "$log_path"
prometheus_executable="$current_dir/prometheus_AMD64"
if [[ "$ARCH" == "aarch64" || "$ARCH" == "arm64" ]]; then
  prometheus_executable="$current_dir/prometheus_ARM64"
fi
prometheus_config="$current_dir/prometheus.yml"
web_config="$current_dir/config.yml"
prometheus_retention_time="${PROMETHEUS_RETENTION_TIME:-90d}"
prometheus_retention_size="${PROMETHEUS_RETENTION_SIZE:-10GB}"

if [ -f "$prometheus_executable" ] && [ -f "$prometheus_config" ]; then
    echo "找到 Prometheus 可执行文件和配置文件，准备创建 systemd 服务..." >> "$log_path"
    echo "Prometheus 限制: retention.time=$prometheus_retention_time retention.size=$prometheus_retention_size" >> "$log_path"

    # 确保日志目录存在
    if [ ! -d "/var/log/prometheus" ]; then
        sudo mkdir -p /var/log/prometheus
        echo "创建日志目录 /var/log/prometheus" >> "$log_path"
    fi

    # 创建 systemd 服务文件
    echo "[Unit]
Description=Prometheus Monitoring System
Documentation=Prometheus Monitoring System
After=network.target

[Service]
User=root
ExecStart=$prometheus_executable --enable-feature=promql-extended-range-selectors --config.file=$prometheus_config --web.listen-address=:9090  --storage.tsdb.retention.time=$prometheus_retention_time --storage.tsdb.retention.size=$prometheus_retention_size --web.config.file=$web_config --storage.tsdb.path=/usr/local/aio-monitor/prometheus-data
ExecReload=/bin/kill -s HUP \$MAINPID
Restart=always
RestartSec=5s

StandardOutput=append:/var/log/prometheus/prometheus.log
StandardError=append:/var/log/prometheus/prometheus.log

[Install]
WantedBy=multi-user.target" | sudo tee /usr/lib/systemd/system/prometheus.service > /dev/null

    # 重新加载 systemd
    sudo systemctl daemon-reload
    sudo systemctl enable --now prometheus >> "$log_path" 2>&1

    # 启动 Prometheus 服务
    sudo systemctl restart prometheus.service

    echo "prometheus $(if systemctl is-active --quiet prometheus; then echo 成功; else echo 失败; fi)启动" >> "$log_path"
else
    echo "没有找到 Prometheus 可执行文件或配置文件，安装服务失败。" >> "$log_path"
fi

echo "--------- 7. 配置日志轮转 -----------" >> "$log_path"
cat << 'EOF' | sudo tee /etc/logrotate.d/aio-monitor > /dev/null
/var/log/node_exporter/*.log
/var/log/gpu_exporter/*.log
/var/log/pushgateway/*.log
/var/log/prometheus/*.log {
    daily
    rotate 7
    missingok
    notifempty
    copytruncate
    maxsize 100M
}
EOF
echo "日志轮转配置完成" >> "$log_path"

echo "--------- 安装流程结束，请查看日志确认状态 -----------" >> "$log_path"
