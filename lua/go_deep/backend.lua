local client = require("go_deep.client")

---@class go_deep.backend
---@field public plugin_root string | nil
---@field public built_binary string | nil
---@field public built_version_file string | nil
local M = {}

local module_path = debug.getinfo(1, "S").source:sub(2)
local backend_build_version = "v0.0.16"

M.plugin_root =
	vim.fn.fnamemodify(vim.api.nvim_get_runtime_file("lua/go_deep/init.lua", false)[1] or module_path, ":p:h:h:h")
M.built_binary = M.plugin_root and vim.fs.joinpath(M.plugin_root, "bin", "go-deep")
M.built_version_file = M.plugin_root and vim.fs.joinpath(M.plugin_root, "bin", "go-deep.version")

---@param path string | nil
---@return boolean
local function read_build_version(path)
	if not path or vim.fn.filereadable(path) ~= 1 then
		return false
	end
	local ok, lines = pcall(vim.fn.readfile, path)
	if not ok or type(lines) ~= "table" or type(lines[1]) ~= "string" then
		return false
	end
	return vim.trim(lines[1]) == backend_build_version
end

local function parse_go_version(version)
	local major, minor = version:match("go(%d+)%.(%d+)")
	return tonumber(major), tonumber(minor)
end

local function backend_parser_is_stale()
	if vim.fn.executable("go") ~= 1 then
		return false
	end
	local current = vim.system({ "go", "env", "GOVERSION" }, { text = true }):wait()
	local built = vim.system({ "go", "version", "-m", M.built_binary }, { text = true }):wait()
	if current.code ~= 0 or built.code ~= 0 then
		return true
	end
	local current_major, current_minor = parse_go_version(vim.trim(current.stdout or ""))
	local built_major, built_minor = parse_go_version(vim.trim(built.stdout or ""))
	if not current_major or not built_major then
		return true
	end
	return built_major < current_major or (built_major == current_major and built_minor < current_minor)
end

---@return boolean
local function needs_rebuild()
	if not M.built_binary or not M.built_version_file then
		return true
	end
	if vim.fn.executable(M.built_binary) ~= 1 then
		return true
	end
	return not read_build_version(M.built_version_file) or backend_parser_is_stale()
end

---@param path string | nil
---@param opts go_deep.Config | nil
---@return boolean
function M.build(path, opts)
	path = path or M.plugin_root
	if not path then
		vim.notify("[go-deep] could not infer plugin root. pass require('go_deep').build(path)", vim.log.levels.ERROR)
		return false
	end

	if vim.fn.executable("go") ~= 1 then
		vim.notify("[go-deep] Go is not available; cannot build plugin-local backend", vim.log.levels.ERROR)
		return false
	end

	local go_version = vim.trim(vim.fn.system({ "go", "env", "GOVERSION" }))
	local major, minor = go_version:match("^go(%d+)%.(%d+)")
	major = tonumber(major)
	minor = tonumber(minor)
	if not major or not minor or major < 1 or (major == 1 and minor < 25) then
		vim.notify("[go-deep] Go 1.25+ is required to build from source; found " .. go_version, vim.log.levels.ERROR)
		return false
	end

	local go_dir = vim.fs.joinpath(path, "go")
	if vim.fn.isdirectory(go_dir) ~= 1 then
		vim.notify("[go-deep] missing Go source directory: " .. go_dir, vim.log.levels.ERROR)
		return false
	end

	local bin_path = vim.fs.joinpath(path, "bin", "go-deep")
	local stamp_path = vim.fs.joinpath(path, "bin", "go-deep.version")
	vim.fn.mkdir(vim.fs.dirname(bin_path), "p")

	vim.notify("[go-deep] building backend...", vim.log.levels.INFO)

	local result = vim.system({ "go", "build", "-o", bin_path, "." }, { cwd = go_dir, text = true }):wait()
	local exit_code = result.code
	local out = (result.stderr or "") .. (result.stdout or "")

	out = out:gsub("\n$", "")

	if exit_code == 0 then
		vim.fn.writefile({ backend_build_version }, stamp_path)
		vim.notify("[go-deep] backend built successfully", vim.log.levels.INFO)
	else
		vim.notify("[go-deep] build failed (exit " .. exit_code .. ")\n" .. out, vim.log.levels.ERROR)
	end
	if exit_code ~= 0 then
		return false
	end

	if opts and opts.index == false then
		return true
	end

	vim.notify("[go-deep] building stdlib index...", vim.log.levels.INFO)
	local index_result = vim.system({
		bin_path,
		"build-index",
		"--index-file-path=" .. tostring(opts and opts.index_file_path or ""),
	}, { cwd = path, text = true }):wait()
	local index_exit_code = index_result.code
	local index_out = (index_result.stderr or "") .. (index_result.stdout or "")
	index_out = index_out:gsub("\n$", "")
	if index_exit_code == 0 then
		vim.notify("[go-deep] stdlib index built successfully", vim.log.levels.INFO)
		return true
	end
	vim.notify(
		"[go-deep] stdlib index build failed (exit " .. index_exit_code .. ")\n" .. index_out,
		vim.log.levels.ERROR
	)
	return false
end

---@param opts table
function M.ensure(opts)
	if client.is_running() then
		return
	end
	if needs_rebuild() and not M.build(nil, opts) then
		return
	end

	local binary = M.built_binary and vim.fn.executable(M.built_binary) == 1 and M.built_binary or nil
	if not binary then
		if opts.notifications then
			vim.notify("[go-deep] backend binary not found under the plugin root", vim.log.levels.ERROR)
		end
		return
	end

	client.start(binary, opts)
end

return M
