local treesitter = require("go_deep.treesitter")

---@class go_deep.client
local M = {}

---@class go_deep.client.State
---@field public channel integer | nil
---@field public job_id integer | nil
---@field public next_request_id integer
---@field public pending table<integer, go_deep.client.PendingCallback>

---@class go_deep.client.PendingCallback
---@field public on_items fun(reply: go_deep.client.Reply)
---@field public on_error fun(err: string)

---@class go_deep.client.Reply
---@field public request_id integer
---@field public items table[]
---@field public final boolean

---@type go_deep.client.State
local state = {
	channel = nil,
	job_id = nil,
	next_request_id = 0,
	pending = {},
}

---@param err string
local function fail_pending(err)
	local pending = state.pending
	state.pending = {}
	for _, handlers in pairs(pending) do
		if handlers and handlers.on_error then
			pcall(handlers.on_error, err)
		end
	end
end

function M.reset_pending()
	state.pending = {}
	state.next_request_id = 0
end

---@return boolean
function M.is_running()
	if not state.job_id then
		return false
	end
	return vim.fn.jobwait({ state.job_id }, 0)[1] == -1
end

function M.stop()
	local job_id = state.job_id
	if not job_id then
		return
	end
	state.job_id = nil
	state.channel = nil
	fail_pending("backend stopped")
	pcall(vim.fn.jobstop, job_id)
end

---@param binary string
---@param opts table
function M.start(binary, opts)
	if M.is_running() then
		return
	end

	local ok, result = pcall(function()
		return vim.fn.jobstart({
			binary,
			"serve",
			"--index=" .. tostring(opts.index),
			"--index-file-path=" .. tostring(opts.index_file_path or ""),
			"--max-items=" .. opts.max_items,
			"--max-from-same-package=" .. (opts.max_from_same_package or 4),
			"--workspace-timeout=" .. (opts.workspace_timeout or 15),
			"--workspace-symbols=" .. tostring(opts.workspace_symbols),
			"--completion-cache=" .. tostring(opts.completion_cache),
			"--exclude-imported=" .. tostring(opts.exclude_imported_packages),
			"--exclude-vendored=" .. tostring(opts.exclude_vendored_packages),
			"--exclude-internal=" .. tostring(opts.exclude_internal_packages),
			"--exclude-test-files=" .. tostring(opts.exclude_test_files),
		}, {
			rpc = true,
			on_exit = function(_, code, _)
				state.channel = nil
				state.job_id = nil
				fail_pending("backend exited with code " .. code)
				if code ~= 0 and code ~= 143 then
					if opts.notifications then
						vim.notify("[go-deep] backend exited with code " .. code, vim.log.levels.ERROR)
					end
				end
			end,
		})
	end)

	if not ok or result <= 0 then
		if opts.notifications then
			vim.notify("[go-deep] failed to start backend: " .. tostring(result), vim.log.levels.ERROR)
		end
		return
	end

	state.job_id = result
	state.channel = result
end

---@class go_deep.client.Request
---@field public prefix string
---@field public filepath string
---@field public cwd string
---@field public workspace_root string | nil
---@field public imported_paths table<string, string>
---@field public min_prefix_length integer | nil
---@field public options table | nil

---@class go_deep.client.RequestHandlers
---@field public on_items fun(reply: go_deep.client.Reply) | nil
---@field public on_error fun(err: string) | nil

---@param req go_deep.client.Request
---@param handlers go_deep.client.RequestHandlers | nil
---@return boolean
---@return fun()
local function request(method, req, handlers)
	if not state.channel then
		return false, function() end
	end

	state.next_request_id = state.next_request_id + 1
	local request_id = state.next_request_id
	if handlers then
		state.pending[request_id] = handlers
	end

	local ok, err = pcall(
		vim.rpcnotify,
		state.channel,
		method,
		vim.tbl_extend("keep", {
			request_id = request_id,
		}, req)
	)

	if not ok then
		state.pending[request_id] = nil
		if handlers and handlers.on_error then
			handlers.on_error(tostring(err))
		end
		return false, function() end
	end

	return true, function()
		state.pending[request_id] = nil
	end
end

function M.has_gopls(bufnr)
	for _, lsp in ipairs(vim.lsp.get_clients({ bufnr = bufnr })) do
		if lsp.name == "gopls" then
			return true
		end
	end
	return false
end

---@param bufnr integer
---@param filepath string
---@return string | nil
local function workspace_root(bufnr, filepath)
	if filepath == "" then
		return nil
	end

	local root
	local function consider(path)
		if type(path) == "string" and path ~= "" then
			path = vim.fs.normalize(path)
			if vim.fs.relpath(path, filepath) and (not root or #path > #root) then
				root = path
			end
		end
	end

	for _, lsp in ipairs(vim.lsp.get_clients({ bufnr = bufnr, name = "gopls" })) do
		local folders = lsp.workspace_folders
		if type(folders) == "table" and #folders > 0 then
			for _, folder in ipairs(folders) do
				if vim.startswith(folder.uri, "file://") then
					consider(vim.uri_to_fname(folder.uri))
				end
			end
		else
			consider(lsp.root_dir or (lsp.config and lsp.config.root_dir))
		end
	end
	return root
end

---@param bufnr integer
---@param prefix string
---@param opts go_deep.Config
---@param handlers go_deep.client.RequestHandlers
---@return boolean
---@return fun()
function M.complete(bufnr, prefix, opts, handlers)
	local imported_paths = treesitter.get_imported_paths(bufnr)

	if next(imported_paths) == nil then
		imported_paths = vim.empty_dict()
	end

	local filepath = vim.api.nvim_buf_get_name(bufnr)
	local req = {
		prefix = prefix,
		filepath = filepath,
		cwd = vim.fn.getcwd(),
		workspace_root = workspace_root(bufnr, filepath),
		imported_paths = imported_paths,
	}
	if opts then
		req.options = {
			max_items = opts.max_items,
			max_from_same_package = opts.max_from_same_package,
			workspace_symbols = opts.workspace_symbols,
			exclude_imported = opts.exclude_imported_packages,
			exclude_vendored = opts.exclude_vendored_packages,
			exclude_internal = opts.exclude_internal_packages,
			exclude_test_files = opts.exclude_test_files,
		}
	end
	return request("symbols", req, handlers)
end

---@param reply go_deep.client.Reply
function M._dispatch(reply)
	if type(reply) ~= "table" or type(reply.request_id) ~= "number" then
		return
	end

	local pending = state.pending[reply.request_id]
	if not pending then
		return
	end

	if pending.on_items then
		pending.on_items(reply)
	end
	if reply.final then
		state.pending[reply.request_id] = nil
	end
end

vim.api.nvim_create_autocmd("VimLeavePre", {
	group = vim.api.nvim_create_augroup("go_deep_client", { clear = true }),
	callback = M.stop,
})

return M
