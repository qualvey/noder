-- 请求日志增加请求体/响应体，便于前端排查 500 与对账请求参数。
ALTER TABLE service_request_logs ADD COLUMN request_body TEXT;
ALTER TABLE service_request_logs ADD COLUMN response_body TEXT;
ALTER TABLE request_logs ADD COLUMN request_body TEXT;
ALTER TABLE request_logs ADD COLUMN response_body TEXT;
