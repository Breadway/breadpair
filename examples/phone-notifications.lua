-- Shows phone notifications from chosen apps on the desktop. Without a module
-- like this one, they are only events.
local M = bread.module({ name = "phone-notifications", version = "1.0.0" })

local show = {
    ["com.whatsapp"] = true,
}

function M.on_load()
    bread.on("bread.phone.notification", function(event)
        if show[event.data.package] then
            bread.emit("bread.command.phone.show", { id = event.data.id })
        end
    end)
end

return M
