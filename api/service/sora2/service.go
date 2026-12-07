package sora2

// * +++++++++++++++++++++++++++++++++++++++++++++++++++++++++++
// * Copyright 2023 The Geek-AI Authors. All rights reserved.
// * Use of this source code is governed by a Apache-2.0 license
// * that can be found in the LICENSE file.
// * @Author yangjian102621@163.com
// * +++++++++++++++++++++++++++++++++++++++++++++++++++++++++++

import (
	"chatplus/core/types"
	logger2 "chatplus/logger"
	"chatplus/service"
	"chatplus/service/oss"
	"chatplus/store"
	"chatplus/store/model"
	"chatplus/utils"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"

	"github.com/imroc/req/v3"
	"gorm.io/gorm"
)

var logger = logger2.GetLogger()
var sora2TaskTimeout = 30 * time.Minute

// Muse Video：POST/GET https://api.seedance.nz/v1/video/generations[/{task_id}]
const museAPIBase = "https://api.seedance.nz"
const museGenerationsPath = "/v1/video/generations"
const museModel = "zhenzhen-video-muse"

func isLegacyVideoChannel(apiURL string) bool {
	u := strings.ToLower(strings.TrimSpace(apiURL))
	if u == "" || strings.Contains(u, "/v1/video/generations") {
		return false
	}
	return strings.Contains(u, "apilio.ai") ||
		strings.Contains(u, "bltcy.ai") ||
		strings.Contains(u, "/v2/videos/generations") ||
		strings.Contains(u, "/seedance/")
}

func buildSora2CreateURL(apiURL string) string {
	apiURL = strings.TrimRight(strings.TrimSpace(apiURL), "/")
	if apiURL == "" || isLegacyVideoChannel(apiURL) {
		return museAPIBase + museGenerationsPath
	}
	if strings.Contains(apiURL, "/v1/video/generations") {
		return apiURL
	}
	return apiURL + museGenerationsPath
}

func buildSora2QueryURL(apiURL, taskId string) string {
	base := strings.TrimRight(strings.TrimSpace(apiURL), "/")
	taskId = strings.TrimSpace(taskId)
	if base == "" {
		return museAPIBase + museGenerationsPath + "/" + taskId
	}
	// 已完成或仍在跑的旧任务继续查原来的上游，避免换接口后查不到
	if strings.Contains(base, "/v2/videos/generations") {
		return base + "/" + taskId
	}
	if strings.Contains(base, "/seedance/") || strings.Contains(base, "bltcy.ai") {
		if strings.HasSuffix(base, "/tasks") {
			return base + "/" + taskId
		}
		return base + "/tasks/" + taskId
	}
	if strings.Contains(base, "/v1/video/generations") {
		return base + "/" + taskId
	}
	return buildSora2CreateURL(base) + "/" + taskId
}

func normalizeMuseDuration(raw string) int {
	n := 10
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			n = v
		}
	}
	if n < 2 {
		n = 2
	}
	if n > 10 {
		n = 10
	}
	return n
}

func normalizeMuseAspectRatio(raw string) string {
	switch strings.TrimSpace(raw) {
	case "1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3":
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

func normalizeProgress(progress string) string {
	progress = strings.TrimSpace(progress)
	progress = strings.TrimSuffix(progress, "%")
	if progress == "" {
		return "0"
	}
	return progress
}

type Service struct {
	httpClient    *req.Client
	db            *gorm.DB
	uploadManager *oss.UploaderManager
	taskQueue     *store.RedisQueue
	notifyQueue   *store.RedisQueue
	wsService     *service.WebsocketService
	clientIds     map[uint]string
	userService   *service.UserService
}

func NewService(db *gorm.DB, manager *oss.UploaderManager, redisCli *redis.Client, wsService *service.WebsocketService, userService *service.UserService) *Service {
	return &Service{
		httpClient:    req.C().SetTimeout(time.Minute).SetUserAgent("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/123.0.0.0 Safari/537.36"),
		db:            db,
		taskQueue:     store.NewRedisQueue("Sora2_Task_Queue", redisCli),
		notifyQueue:   store.NewRedisQueue("Sora2_Notify_Queue", redisCli),
		wsService:     wsService,
		uploadManager: manager,
		clientIds:     map[uint]string{},
		userService:   userService,
	}
}

func (s *Service) PushTask(task types.Sora2Task) {
	logger.Infof("add a new Sora2 task to the task list: %+v", task)
	s.taskQueue.RPush(task)
}

func (s *Service) Run() {

	logger.Info("进入到sora2调试页面")
	// 将数据库中未提交的任务加载到队列
	var jobs []model.Sora2Job
	s.db.Where("status", "pending").Find(&jobs)
	logger.Info(jobs)
	for _, v := range jobs {
		var task types.Sora2Task
		err := utils.JsonDecode(v.TaskInfo, &task)
		if err != nil {
			logger.Errorf("decode task info with error: %v", err)
			continue
		}
		task.Id = v.Id
		s.PushTask(task)
		s.clientIds[v.Id] = task.ClientId
	}
	logger.Info("Starting Sora2 job consumer...")
	go func() {
		for {
			var task types.Sora2Task
			err := s.taskQueue.LPop(&task)
			if err != nil {
				logger.Errorf("taking task with error: %v", err)
				continue
			}

			// Sora2 原生支持中文，无需翻译
			// Sora2 can understand Chinese prompts natively, no translation needed
			// This avoids translation loss and improves user experience
			//if utils.HasChinese(task.Prompt) {
			//	content, err := utils.OpenAIRequest(s.db, fmt.Sprintf(service.TranslatePromptTemplate, task.Prompt), task.TranslateModelId)
			//	if err == nil {
			//		task.Prompt = content
			//	} else {
			//		logger.Warnf("error with translate prompt: %v", err)
			//	}
			//}

			if task.ClientId != "" {
				s.clientIds[task.Id] = task.ClientId
			}

			var r Sora2RespVo
			r, err = s.Sora2Create(task)
			if err != nil {
				logger.Errorf("create Sora2 task with error: %v", err)
				err = s.db.Model(&model.Sora2Job{Id: task.Id}).UpdateColumns(map[string]interface{}{
					"err_msg":   err.Error(),
					"status":    "failed",
					"power":     0,
					"cover_url": "/images/failed.jpg",
				}).Error
				if err != nil {
					logger.Errorf("update task with error: %v", err)
				}
				s.notifyQueue.RPush(service.NotifyMessage{ClientId: task.ClientId, UserId: task.UserId, JobId: int(task.Id), Message: service.TaskStatusFailed})
				continue
			}

			// 更新任务信息
			err = s.db.Model(&model.Sora2Job{Id: task.Id}).UpdateColumns(map[string]interface{}{
				"task_id":    r.TaskId,
				"channel":    r.Channel,
				"prompt_ext": task.Prompt,
				"status":     "processing", // 任务提交成功后，状态设为 processing
			}).Error
			if err != nil {
				logger.Errorf("update Sora2 task with error: %v", err)
				s.PushTask(task)
			} else {
				logger.Infof("Sora2 task submitted successfully: task_id=%s, job_id=%d", r.TaskId, task.Id)
			}
		}
	}()
}

type Sora2RespVo struct {
	TaskId  string `json:"task_id"`
	Channel string `json:"channel,omitempty"`
}

func (s *Service) Sora2Create(task types.Sora2Task) (Sora2RespVo, error) {
	// 读取 API KEY
	var apiKey model.ApiKey
	session := s.db.Session(&gorm.Session{}).Where("type", "sora").Where("enabled", true)
	if task.Channel != "" {
		session = session.Where("api_url", task.Channel)
	}
	tx := session.Order("last_used_at DESC").First(&apiKey)
	if tx.Error != nil {
		return Sora2RespVo{}, errors.New("no available API KEY for Sora2")
	}

	// Muse Video：固定 720p、带声音，时长 2–10 秒
	task.Params.Model = museModel
	reqBody := map[string]interface{}{
		"prompt":     task.Prompt,
		"model":      museModel,
		"duration":   normalizeMuseDuration(task.Params.Duration),
		"resolution": "720p",
		"n":          1,
		"audio":      true,
	}
	if ratio := normalizeMuseAspectRatio(task.Params.AspectRatio); ratio != "" {
		reqBody["aspect_ratio"] = ratio
	} else {
		reqBody["size"] = "auto"
	}

	if len(task.Images) > 0 {
		images := task.Images
		if len(images) > 9 {
			images = images[:9]
		}
		reqBody["images"] = images
		logger.Infof("图生视频模式，图片数量: %d", len(images))
	}

	var res Sora2RespVo
	apiURL := buildSora2CreateURL(apiKey.ApiURL)
	logger.Infof("Sora2 API URL: %s, request body: %+v", apiURL, reqBody)

	startTime := time.Now()
	r, err := s.httpClient.R().
		SetHeader("Authorization", "Bearer "+apiKey.Value).
		SetHeader("Content-Type", "application/json").
		SetBody(reqBody).
		Post(apiURL)

	elapsed := time.Since(startTime)
	logger.Infof("Sora2 API request completed in %v", elapsed)

	//{
	//    "task_id": "f0aa213c-c09e-4e19-a0e5-c698fe48acf1"
	//}

	if err != nil {
		return Sora2RespVo{}, fmt.Errorf("请求 API 出错：%v", err)
	}

	if r.StatusCode != 200 && r.StatusCode != 201 {
		return Sora2RespVo{}, fmt.Errorf("请求 API 出错：%d, %s", r.StatusCode, r.String())
	}

	body, _ := io.ReadAll(r.Body)
	taskId := extractTaskID(body)
	if taskId == "" {
		return Sora2RespVo{}, fmt.Errorf("提交任务失败：未返回 task_id, body=%s", string(body))
	}
	res.TaskId = taskId

	// update the last_use_at for api key
	apiKey.LastUsedAt = time.Now().Unix()
	session.Updates(&apiKey)
	res.Channel = apiURL
	return res, nil
}

func (s *Service) CheckTaskNotify() {
	go func() {
		logger.Info("Running Sora2 task notify checking ...")
		for {
			var message service.NotifyMessage
			err := s.notifyQueue.LPop(&message)
			if err != nil {
				continue
			}
			logger.Debugf("Receive notify message: %+v", message)
			client := s.wsService.Clients.Get(message.ClientId)
			if client == nil {
				continue
			}
			replyMsg := types.ReplyMessage{
				Channel:  types.ChSora2,
				ClientId: message.ClientId,
				Type:     types.WsMiddle,
				Body:     message.Message,
			}
			client.SendJson(replyMsg)
		}
	}()
}

func (s *Service) DownloadFiles() {
	go func() {
		logger.Info("Starting Sora2 download files service...")
		var items []model.Sora2Job
		for {
			// 查询已完成且video_url不为空的任务 且时间是在30分钟内 且up_status为0
			res := s.db.Where("status = ?", "completed").Where("video_url != '' AND video_url IS NOT NULL").Where("created_at > ?", time.Now().Add(-6*time.Hour)).Where("up_status = ?", 0).Find(&items)

			if res.Error != nil {
				logger.Errorf("query completed tasks with error: %v", res.Error)
				time.Sleep(time.Second * 10)
				continue
			}

			if len(items) > 0 {
				logger.Infof("Found %d completed tasks without video_url, starting download...", len(items))
			}

			for _, v := range items {
				if v.WaterURL == "" {
					logger.Warnf("Task %d has no water_url, skipping", v.Id)
					continue
				}

				logger.Infof("try download video: task_id=%d, water_url=%s", v.Id, v.WaterURL)
				videoURL, err := s.uploadManager.GetUploadHandler().PutImg(v.WaterURL, true)
				if err != nil {
					logger.Errorf("download video with error: task_id=%d, error=%v", v.Id, err)
					continue
				}
				logger.Infof("download video success: task_id=%d, video_url=%s", v.Id, videoURL)
				v.VideoURL = videoURL

				if v.CoverURL == "" && v.ThumbnailURL != "" {
					logger.Infof("try download cover: task_id=%d, thumbnail_url=%s", v.Id, v.ThumbnailURL)
					coverURL, err := s.uploadManager.GetUploadHandler().PutImg(v.ThumbnailURL, true)
					if err != nil {
						logger.Errorf("download cover with error: task_id=%d, error=%v", v.Id, err)
					} else {
						logger.Infof("download cover success: task_id=%d, cover_url=%s", v.Id, coverURL)
						v.CoverURL = coverURL
					}
				}

				err = s.db.Model(&model.Sora2Job{Id: v.Id}).UpdateColumns(map[string]interface{}{
					"video_url": v.VideoURL,
					"cover_url": v.CoverURL,
				}).Error
				if err != nil {
					logger.Errorf("update task video_url failed: task_id=%d, error=%v", v.Id, err)
					continue
				}
				logger.Infof("update task video_url success: task_id=%d", v.Id)
				//更新对应的数据库up_status为1
				err = s.db.Model(&model.Sora2Job{Id: v.Id}).UpdateColumns(map[string]interface{}{
					"up_status": 1,
				}).Error
				if err != nil {
					logger.Errorf("update task up_status failed: task_id=%d, error=%v", v.Id, err)
					continue
				}
				logger.Infof("update task up_status success: task_id=%d", v.Id)

				s.notifyQueue.RPush(service.NotifyMessage{ClientId: s.clientIds[v.Id], UserId: v.UserId, JobId: int(v.Id), Message: service.TaskStatusFinished})
			}

			time.Sleep(time.Second * 10)
		}
	}()
}

// SyncTaskProgress 异步拉取任务
func (s *Service) SyncTaskProgress() {
	go func() {
		var jobs []model.Sora2Job
		for {
			res := s.db.Where("status", "processing").Where("task_id <> ?", "").Find(&jobs)
			if res.Error != nil {
				continue
			}

			for _, job := range jobs {
				if time.Since(job.CreatedAt) > sora2TaskTimeout {
					_ = s.db.Model(&model.Sora2Job{Id: job.Id}).UpdateColumns(map[string]interface{}{
						"status":  "failed",
						"err_msg": "任务超时(30分钟未完成)",
					}).Error
					continue
				}
				if err := s.RefreshProcessingJob(&job); err != nil {
					logger.Errorf("query task with error: %v", err)
				}
			}

			// 找出失败且已扣费的任务，退回算力（power>0 表示已扣费；无 task_id 表示从未提交成功）
			s.db.Where("status", "failed").Where("power > ?", 0).Where("task_id <> ?", "").Find(&jobs)
			for _, job := range jobs {
				err := s.userService.IncreasePower(job.UserId, job.Power, model.PowerLog{
					Type:   types.PowerRefund,
					Model:  service.PowerLogModelVideo,
					Remark: fmt.Sprintf("Sora2 任务失败，退回算力。任务ID：%s，Err:%s", job.TaskId, job.ErrMsg),
				})
				if err != nil {
					continue
				}
				// 更新任务状态
				s.db.Model(&job).UpdateColumn("power", 0)
			}
			time.Sleep(time.Second * 10)
		}
	}()
}

// RefreshProcessingJob 向上游查询任务，并把返回的 progress 原样写入任务。
func (s *Service) RefreshProcessingJob(job *model.Sora2Job) error {
	if job == nil || job.Status != "processing" || strings.TrimSpace(job.TaskId) == "" {
		return nil
	}
	task, err := s.QuerySora2Task(job.TaskId, job.Channel)
	if err != nil {
		return err
	}
	logger.Debugf("task: %+v", task)

	status := strings.ToUpper(strings.TrimSpace(task.Status))
	progress := normalizeProgress(task.Progress)
	raw := utils.JsonEncode(task)

	if status == "FAILURE" || status == "FAILED" {
		errMsg := task.FailReason
		if errMsg == "" {
			errMsg = "视频生成失败"
		}
		res := s.db.Model(&model.Sora2Job{}).Where("id = ? AND status = ?", job.Id, "processing").UpdateColumns(map[string]interface{}{
			"status":   "failed",
			"err_msg":  errMsg,
			"raw_data": raw,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			job.Status = "failed"
			job.ErrMsg = errMsg
			job.RawData = raw
			s.pushProgressUpdate(job.Id, "failed", "", "", "", errMsg)
		}
		return nil
	}

	if isVideoTaskSuccess(status, task.Output) {
		res := s.db.Model(&model.Sora2Job{}).Where("id = ? AND status = ?", job.Id, "processing").UpdateColumns(map[string]interface{}{
			"status":    "completed",
			"video_url": task.Output,
			"water_url": task.Output,
			"raw_data":  raw,
			"err_msg":   "",
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			job.Status = "completed"
			job.VideoURL = task.Output
			job.WaterURL = task.Output
			job.RawData = raw
			job.ErrMsg = ""
			if job.Power > 0 {
				service.NotifyAppPlazaPowerConsumed(
					s.db,
					uint(job.UserId),
					float64(job.Power),
					service.PowerLogModelVideo,
					fmt.Sprintf("sora2:%d", job.Id),
				)
			}
			s.pushProgressUpdate(job.Id, "100", task.Output, "", task.Output, "")
		}
		return nil
	}

	res := s.db.Model(&model.Sora2Job{}).Where("id = ? AND status = ?", job.Id, "processing").UpdateColumns(map[string]interface{}{
		"status":   "processing",
		"raw_data": raw,
	})
	if res.Error != nil {
		return res.Error
	}
	job.RawData = raw
	logger.Infof("Sora2任务处理中: task_id=%s, job_id=%d, progress=%s", job.TaskId, job.Id, progress)
	s.pushProgressUpdate(job.Id, progress, "", "", "", "")
	return nil
}

func isVideoTaskSuccess(status, output string) bool {
	switch status {
	case "SUCCESS", "COMPLETED":
		return true
	case "IN_PROGRESS", "PROCESSING", "QUEUED", "PENDING", "NOT_START", "SUBMITTED", "RUNNING":
		return false
	default:
		return strings.TrimSpace(output) != ""
	}
}

type Sora2TaskVo struct {
	TaskId     string `json:"task_id"`
	Status     string `json:"status"`
	FailReason string `json:"fail_reason"`
	Progress   string `json:"progress"`
	Duration   string `json:"duration"`
	Output     string `json:"output"`
}

func (s *Service) QuerySora2Task(taskId string, channel string) (Sora2TaskVo, error) {
	// 读取 API KEY
	var apiKey model.ApiKey
	err := s.db.Session(&gorm.Session{}).Where("type", "sora").
		Where("enabled", true).
		Order("last_used_at DESC").First(&apiKey).Error
	if err != nil {
		return Sora2TaskVo{}, errors.New("no available API KEY for Sora2")
	}
	// 优先用任务记录的 channel（创建时的完整 generations URL），否则用当前 key
	baseURL := channel
	if strings.TrimSpace(baseURL) == "" {
		baseURL = apiKey.ApiURL
	}

	apiURL := buildSora2QueryURL(baseURL, taskId)
	logger.Infof("Sora2 query URL: %s", apiURL)

	r, err := s.httpClient.R().SetHeader("Authorization", "Bearer "+apiKey.Value).Get(apiURL)
	if err != nil {
		return Sora2TaskVo{}, fmt.Errorf("请求 API 失败：%v", err)
	}
	defer r.Body.Close()

	if r.StatusCode != 200 {
		return Sora2TaskVo{}, fmt.Errorf("API 返回失败：%v", r.String())
	}

	body, _ := io.ReadAll(r.Body)
	res, err := parseVideoTask(body)
	if err != nil {
		return Sora2TaskVo{}, fmt.Errorf("解析API数据失败：%v, %s", err, string(body))
	}
	if res.TaskId == "" {
		res.TaskId = taskId
	}
	return res, nil
}

func extractTaskID(body []byte) string {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return ""
	}
	if id := firstString(root, "task_id", "id"); id != "" {
		return id
	}
	if data, ok := root["data"].(map[string]interface{}); ok {
		return firstString(data, "task_id", "id")
	}
	return ""
}

func parseVideoTask(body []byte) (Sora2TaskVo, error) {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return Sora2TaskVo{}, err
	}
	node := root
	if data, ok := root["data"].(map[string]interface{}); ok && hasTaskFields(data) {
		node = data
	}
	res := Sora2TaskVo{
		TaskId:     firstString(node, "task_id", "id"),
		Status:     firstString(node, "status"),
		FailReason: firstString(node, "fail_reason"),
		Progress:   scalarString(node["progress"]),
		Duration:   scalarString(node["duration"]),
		Output:     firstString(node, "result_url", "output", "video_url"),
	}
	if inner, ok := node["data"].(map[string]interface{}); ok {
		if res.Output == "" {
			res.Output = firstString(inner, "output", "result_url", "video_url")
		}
		if res.Duration == "" {
			res.Duration = scalarString(inner["duration"])
		}
		if content, ok := inner["content"].(map[string]interface{}); ok && res.Output == "" {
			res.Output = firstString(content, "video_url", "url")
		}
	}
	if res.FailReason == "" {
		if errObj, ok := node["error"].(map[string]interface{}); ok {
			res.FailReason = firstString(errObj, "message")
		} else if errObj, ok := root["error"].(map[string]interface{}); ok {
			res.FailReason = firstString(errObj, "message")
		}
	}
	return res, nil
}

func hasTaskFields(data map[string]interface{}) bool {
	_, status := data["status"]
	_, result := data["result_url"]
	_, taskID := data["task_id"]
	_, output := data["output"]
	return status || result || taskID || output
}

func firstString(m map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if s := scalarString(m[key]); s != "" {
			return s
		}
	}
	return ""
}

func scalarString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case json.Number:
		return t.String()
	default:
		return ""
	}
}

// pushProgressUpdate 推送进度更新到WebSocket
func (s *Service) pushProgressUpdate(taskId uint, progress string, videoURL, coverURL, waterURL, errMsg string) {
	// 查找任务信息
	var job model.Sora2Job
	err := s.db.Where("id = ?", taskId).First(&job).Error
	if err != nil {
		logger.Errorf("find task for websocket push error: %v", err)
		return
	}

	// 构建进度消息 - 直接发送API响应格式，而不是包装在raw_data中
	var bodyData gin.H

	// 如果有raw_data，解析它作为body
	if job.RawData != "" {
		var rawData map[string]interface{}
		if err := json.Unmarshal([]byte(job.RawData), &rawData); err == nil {
			bodyData = gin.H(rawData)
			// 确保包含job_id用于前端匹配
			bodyData["job_id"] = job.Id
		} else {
			// 如果解析失败，使用默认格式
			bodyData = gin.H{
				"task_id":   job.TaskId,
				"progress":  progress,
				"video_url": videoURL,
				"cover_url": coverURL,
				"water_url": waterURL,
				"err_msg":   errMsg,
				"status":    s.mapProgressToStatus(progress),
				"job_id":    job.Id,
			}
		}
	} else {
		// 如果没有raw_data，使用默认格式
		bodyData = gin.H{
			"task_id":   job.TaskId,
			"progress":  progress,
			"video_url": videoURL,
			"cover_url": coverURL,
			"water_url": waterURL,
			"err_msg":   errMsg,
			"status":    s.mapProgressToStatus(progress),
			"job_id":    job.Id,
		}
	}

	progressMsg := types.ReplyMessage{
		Channel:  types.ChSora2,
		ClientId: "",
		Type:     types.WsMiddle,
		Body:     bodyData,
	}

	// 发送给特定用户的所有客户端
	if job.UserId > 0 {
		clients := s.wsService.Clients.ToList()
		logger.Infof("推送Sora2进度更新: task_id=%s, progress=%s, user_id=%d, clients_count=%d", job.TaskId, progress, job.UserId, len(clients))
		logger.Infof("WebSocket消息内容: %+v", progressMsg)
		for _, client := range clients {
			// 这里需要根据实际情况获取用户ID，暂时发送给所有客户端
			client.SendJson(progressMsg)
		}
	} else {
		logger.Warnf("任务没有用户ID，无法发送WebSocket消息: job_id=%d", job.Id)
	}

	// 如果有ClientId，也发送给特定客户端
	if clientId, exists := s.clientIds[taskId]; exists {
		if client := s.wsService.Clients.Get(clientId); client != nil {
			client.SendJson(progressMsg)
		}
	}
}

// mapProgressToStatus 将进度值映射为状态
func (s *Service) mapProgressToStatus(progress string) string {
	switch progress {
	case "0":
		return "NOT_START"
	case "100":
		return "SUCCESS"
	case "failed", "error":
		return "FAILURE"
	default:
		// 如果是数字，检查是否在1-99之间
		if progress >= "1" && progress <= "99" {
			return "IN_PROGRESS"
		}
		return "NOT_START"
	}
}
